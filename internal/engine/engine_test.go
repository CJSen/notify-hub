package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/config"
	"notifyhub/internal/engine"
	"notifyhub/internal/logx"
	"notifyhub/internal/model"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
)

// mockSender 用 mode 控制行为：ok / fail / flaky:N / retryable / panic
type mockSender struct {
	mu    sync.Mutex
	calls map[string]int
	last  map[string]string // mode -> 最后一次收到的正文，供断言实际发送内容
}

func (m *mockSender) Type() string { return "mock" }
func (m *mockSender) Validate(cfg map[string]string) error {
	if cfg["mode"] == "" {
		return errors.New("mode required")
	}
	return nil
}
func (m *mockSender) MaxChars() int                    { return 1000 }
func (m *mockSender) Rate() adapter.Rate               { return adapter.Rate{PerMinute: 6000} }
func (m *mockSender) RateKey(map[string]string) string { return "" }

func (m *mockSender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	m.mu.Lock()
	m.calls[cfg["mode"]]++
	n := m.calls[cfg["mode"]]
	if m.last != nil {
		m.last[cfg["mode"]] = msg.Content
	}
	m.mu.Unlock()
	switch cfg["mode"] {
	case "ok":
		return adapter.Result{PlatformMsgID: "m-1"}, nil
	case "panic":
		panic("boom")
	case "retryable":
		return adapter.Result{}, adapter.NewError(adapter.ErrRetryable, 500, "50001", "platform 500")
	case "flaky":
		var limit int
		json.Unmarshal([]byte(cfg["limit"]), &limit)
		if n <= limit {
			return adapter.Result{}, adapter.NewError(adapter.ErrRetryable, 500, "", "temporary")
		}
		return adapter.Result{PlatformMsgID: "m-flaky"}, nil
	default:
		return adapter.Result{}, adapter.NewError(adapter.ErrConfig, 401, "11244", "invalid secret")
	}
}

func setup(t *testing.T) (*engine.Engine, *store.Store, *secret.Keyring, *mockSender) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, MasterKey: ""}
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(filepath.Join(dir, "test.db")); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := st.EnsureDefaults(context.Background()); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	_ = cfg
	kr, err := secret.Load(dir, "")
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	reg := adapter.NewRegistry()
	ms := &mockSender{calls: map[string]int{}, last: map[string]string{}}
	reg.Register(ms)
	eng, err := engine.New(st, kr, logx.New("error"), reg, nil)
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	return eng, st, kr, ms
}

func addChannel(t *testing.T, st *store.Store, kr *secret.Keyring, name, mode string) string {
	t.Helper()
	cfg := map[string]string{"mode": mode}
	if mode == "flaky" {
		cfg["limit"] = "1"
	}
	payload, _ := json.Marshal(cfg)
	enc, err := kr.Encrypt(payload)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	id, err := st.CreateChannel(context.Background(), store.ChannelInput{
		Name: name, Type: "mock", ConfigEnc: enc, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create channel %s: %v", name, err)
	}
	return id
}

func mustReload(t *testing.T, eng *engine.Engine) {
	t.Helper()
	if err := eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
}

func TestNotifySingleChannelSuccess(t *testing.T) {
	eng, st, kr, _ := setup(t)
	addChannel(t, st, kr, "qq-main", "ok")
	mustReload(t, eng)

	out := eng.Notify(context.Background(), engine.Request{Target: "qq-main", Content: "hello"})
	if out.Status != 200 || out.ErrCode != 0 {
		t.Fatalf("want 200/0, got %d/%d %s", out.Status, out.ErrCode, out.ErrMsg)
	}
	if out.RequestID == "" {
		t.Fatal("request id empty")
	}
	m, err := st.GetMessage(context.Background(), out.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != model.StatusSucceeded || m.ChannelSuccess != 1 {
		t.Fatalf("message status=%s success=%d", m.Status, m.ChannelSuccess)
	}
	ds, _ := st.RecentDeliveries(context.Background(), m.ID)
	if len(ds) != 1 || ds[0].Status != model.DeliverySuccess || ds[0].PlatformMsgID != "m-1" {
		t.Fatalf("deliveries: %+v", ds)
	}
}

func TestGroupPartialFailure(t *testing.T) {
	eng, st, kr, _ := setup(t)
	ctx := context.Background()
	okID := addChannel(t, st, kr, "a-ok", "ok")
	badID := addChannel(t, st, kr, "b-bad", "fail")
	gid, err := st.CreateGroup(ctx, "ops", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddGroupMember(ctx, gid, okID); err != nil {
		t.Fatal(err)
	}
	if err := st.AddGroupMember(ctx, gid, badID); err != nil {
		t.Fatal(err)
	}
	mustReload(t, eng)

	out := eng.Notify(ctx, engine.Request{Target: "OPS", Content: "x"}) // 不区分大小写
	if out.Status != 207 || out.ErrCode != 2001 {
		t.Fatalf("want 207/2001, got %d/%d %s", out.Status, out.ErrCode, out.ErrMsg)
	}
	if out.ErrMsg != "partial failed: b-bad" {
		t.Fatalf("errmsg = %q", out.ErrMsg)
	}
}

func TestFallbackUsedWhenAllFail(t *testing.T) {
	eng, st, kr, ms := setup(t)
	ctx := context.Background()
	addChannel(t, st, kr, "bad", "fail")
	fbID := addChannel(t, st, kr, "fb", "ok")
	if err := st.SetSetting(ctx, "fallback_channel_id", fbID); err != nil {
		t.Fatal(err)
	}
	mustReload(t, eng)

	out := eng.Notify(ctx, engine.Request{Target: "bad", Content: "y"})
	if out.Status != 200 || out.FallbackUsed != "fb" {
		t.Fatalf("want 200 with fallback fb, got %d %s fallback=%q", out.Status, out.ErrMsg, out.FallbackUsed)
	}
	m, _ := st.GetMessage(ctx, out.RequestID)
	if m.Status != model.StatusFallbackSucceeded || !m.FallbackUsed {
		t.Fatalf("status=%s fallback=%v", m.Status, m.FallbackUsed)
	}
	// 转投兜底的正文尾部必须另起一行标明来源，接收方与投递日志看到的一致
	got := ms.last["ok"]
	if !strings.Contains(got, "\n\n—— 本条消息经兜底通道「fb」送达 · ") {
		t.Fatalf("fallback content missing notice: %q", got)
	}
	// 落库正文仍是原文，提示只在发送时追加（日志展示层自行拼接）
	if m.Content != "y" {
		t.Fatalf("stored content should stay raw, got %q", m.Content)
	}
}

func TestAllFailWithoutFallback(t *testing.T) {
	eng, st, kr, _ := setup(t)
	addChannel(t, st, kr, "bad", "fail")
	mustReload(t, eng)

	out := eng.Notify(context.Background(), engine.Request{Target: "bad", Content: "z"})
	if out.Status != 500 || out.ErrCode != 6002 || out.ErrMsg != "all channels failed" {
		t.Fatalf("got %d/%d %q", out.Status, out.ErrCode, out.ErrMsg)
	}
}

func TestDedupSuppression(t *testing.T) {
	eng, st, kr, _ := setup(t)
	addChannel(t, st, kr, "c1", "ok")
	mustReload(t, eng)
	ctx := context.Background()
	req := engine.Request{Target: "c1", Title: "t", Content: "same"}
	for i := 0; i < 3; i++ {
		if out := eng.Notify(ctx, req); out.Status != 200 {
			t.Fatalf("call %d: %d %s", i+1, out.Status, out.ErrMsg)
		}
	}
	out := eng.Notify(ctx, req)
	if out.Status != 429 || out.ErrCode != 5002 {
		t.Fatalf("want 429/5002, got %d/%d", out.Status, out.ErrCode)
	}
	if out.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", out.RetryAfter)
	}
	m, err := st.GetMessage(ctx, out.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != model.KindSuppressed || m.Status != model.StatusRejected {
		t.Fatalf("suppressed record kind=%s status=%s", m.Kind, m.Status)
	}
	// 改内容应放行
	if out := eng.Notify(ctx, engine.Request{Target: "c1", Title: "t", Content: "same!"}); out.Status != 200 {
		t.Fatalf("changed content got %d", out.Status)
	}
}

func TestTargetNotFoundAndDisabled(t *testing.T) {
	eng, st, kr, _ := setup(t)
	id := addChannel(t, st, kr, "off", "ok")
	if err := st.SetChannelEnabled(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
	mustReload(t, eng)

	if out := eng.Notify(context.Background(), engine.Request{Target: "nope", Content: "a"}); out.ErrCode != 4001 {
		t.Fatalf("want 4001, got %d", out.ErrCode)
	}
	if out := eng.Notify(context.Background(), engine.Request{Target: "off", Content: "a"}); out.ErrCode != 4003 {
		t.Fatalf("want 4003, got %d", out.ErrCode)
	}
}

func TestRetryThenSuccess(t *testing.T) {
	eng, st, kr, ms := setup(t)
	ctx := context.Background()
	if err := st.SetSetting(ctx, "retry_backoff", "10ms,10ms"); err != nil {
		t.Fatal(err)
	}
	addChannel(t, st, kr, "flaky", "flaky")
	mustReload(t, eng)

	out := eng.Notify(ctx, engine.Request{Target: "flaky", Content: "r"})
	if out.Status != 200 {
		t.Fatalf("want 200, got %d %s", out.Status, out.ErrMsg)
	}
	ds, _ := st.RecentDeliveries(ctx, out.RequestID)
	if len(ds) != 2 || ds[0].Status != model.DeliveryFailed || ds[1].Status != model.DeliverySuccess {
		t.Fatalf("deliveries: %+v", ds)
	}
	ms.mu.Lock()
	if ms.calls["flaky"] != 2 {
		t.Fatalf("calls=%d", ms.calls["flaky"])
	}
	ms.mu.Unlock()
}

func TestNoRetryOnConfigError(t *testing.T) {
	eng, st, kr, ms := setup(t)
	addChannel(t, st, kr, "bad", "fail")
	mustReload(t, eng)

	out := eng.Notify(context.Background(), engine.Request{Target: "bad", Content: "c"})
	if out.Status != 500 {
		t.Fatalf("want 500, got %d", out.Status)
	}
	ds, _ := st.RecentDeliveries(context.Background(), out.RequestID)
	if len(ds) != 1 || ds[0].ErrorCode != "config_error" {
		t.Fatalf("should not retry 401: %+v", ds)
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.calls["fail"] != 1 {
		t.Fatalf("calls=%d", ms.calls["fail"])
	}
}

func TestPanicIsolated(t *testing.T) {
	eng, st, kr, _ := setup(t)
	ctx := context.Background()
	p := addChannel(t, st, kr, "p", "panic")
	ok := addChannel(t, st, kr, "o", "ok")
	gid, _ := st.CreateGroup(ctx, "mix", "")
	_ = st.AddGroupMember(ctx, gid, p)
	_ = st.AddGroupMember(ctx, gid, ok)
	mustReload(t, eng)

	out := eng.Notify(ctx, engine.Request{Target: "mix", Content: "p"})
	if out.Status != 207 {
		t.Fatalf("want 207, got %d %s", out.Status, out.ErrMsg)
	}
}

func TestHotReloadConfigVersion(t *testing.T) {
	eng, st, kr, _ := setup(t)
	addChannel(t, st, kr, "late", "ok")
	// 未 reload 前不可见
	if out := eng.Notify(context.Background(), engine.Request{Target: "late", Content: "a"}); out.ErrCode != 4001 {
		t.Fatalf("want 4001 before reload, got %d", out.ErrCode)
	}
	mustReload(t, eng)
	if out := eng.Notify(context.Background(), engine.Request{Target: "late", Content: "a"}); out.Status != 200 {
		t.Fatalf("want 200 after reload, got %d", out.Status)
	}
	_ = time.Now
}

func TestNewIDFormat(t *testing.T) {
	id := store.NewID()
	if len(id) != 30 {
		t.Fatalf("want 30 chars, got %d: %s", len(id), id)
	}
	if !strings.HasPrefix(id, "NH") {
		t.Fatalf("want NH prefix, got %s", id)
	}
	ts := id[2:20]
	if _, err := time.ParseInLocation("20060102T150405000", ts, time.Local); err != nil {
		t.Fatalf("invalid local timestamp %q: %v", ts, err)
	}
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	for _, c := range id[20:] {
		if !strings.ContainsRune(alphabet, c) {
			t.Fatalf("invalid suffix char %q in %s", c, id)
		}
	}
}
