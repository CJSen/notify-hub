package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"notifyhub/internal/adapter"
	"notifyhub/internal/api"
	"notifyhub/internal/engine"
	"notifyhub/internal/logx"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
)

const testToken = "nh_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

type okSender struct{}

func (okSender) Type() string                     { return "mock" }
func (okSender) Validate(map[string]string) error { return nil }
func (okSender) MaxChars() int                    { return 1000 }
func (okSender) Rate() adapter.Rate               { return adapter.Rate{PerMinute: 6000} }
func (okSender) RateKey(map[string]string) string { return "" }
func (okSender) Send(context.Context, map[string]string, adapter.Message) (adapter.Result, error) {
	return adapter.Result{PlatformMsgID: "x"}, nil
}

func newServer(t *testing.T) (*api.Server, *store.Store, *secret.Keyring) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "t.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(dbPath); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	kr, err := secret.Load(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	reg := adapter.NewRegistry()
	reg.Register(okSender{})
	eng, err := engine.New(st, kr, logx.New("error"), reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := hashOf(testToken)
	if err := st.SaveSettings(context.Background(), map[string]string{"call_token_hash": hash}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 建一个通道，便于正常路径
	enc, _ := kr.Encrypt([]byte(`{"mode":"ok"}`))
	if _, err := st.CreateChannel(context.Background(), store.ChannelInput{
		Name: "c1", Type: "mock", ConfigEnc: enc, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	return api.New(eng, st, logx.New("error"), false), st, kr
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func do(t *testing.T, h http.Handler, method, path, body, token string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestAuthAndValidation(t *testing.T) {
	srv, _, _ := newServer(t)
	h := srv.Handler()

	rec, body := do(t, h, "POST", "/api/v1/notify", `{"target":"c1","content":"hi"}`, "")
	if rec.Code != 401 || body["errcode"].(float64) != 3001 {
		t.Fatalf("missing token: %d %v", rec.Code, body)
	}

	rec, body = do(t, h, "POST", "/api/v1/notify", `{"target":"c1","content":"hi"}`, "nh_wrong")
	if rec.Code != 401 || body["errcode"].(float64) != 3002 {
		t.Fatalf("bad token: %d %v", rec.Code, body)
	}

	cases := []struct {
		body string
		code float64
	}{
		{`{"content":"hi"}`, 1002},
		{`{"target":"c1"}`, 1003},
		{`{"target":"c1","content":"   "}`, 1003},
		{`{"target":"c1","content":"hi","content_type":"markdown"}`, 1006},
		{`{"target":"c1","content":"hi","wait":"urgent"}`, 1008},
		{`{"target":"c1","content":"hi","link":"ftp://x"}`, 1007},
		{`{"target":"bad name!","content":"hi"}`, 1005},
	}
	for _, c := range cases {
		rec, body := do(t, h, "POST", "/api/v1/notify", c.body, testToken)
		if rec.Code != 400 || body["errcode"].(float64) != c.code {
			t.Fatalf("body %s: got %d %v want %v", c.body, rec.Code, body["errcode"], c.code)
		}
	}

	rec, body = do(t, h, "POST", "/api/v1/notify", `{"target":"c1","content":"hello"}`, testToken)
	if rec.Code != 200 || body["errcode"].(float64) != 0 {
		t.Fatalf("success: %d %v", rec.Code, body)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id")
	}

	// 未知字段与 target_type 必须忽略（BR-01-02/21）
	rec, body = do(t, h, "POST", "/api/v1/notify",
		`{"target":"c1","content":"hi2","target_type":"channel","wait_ms":999999,"foo":1}`, testToken)
	if rec.Code != 200 {
		t.Fatalf("unknown fields should be ignored: %d %v", rec.Code, body)
	}
}

func TestTargetsEndpoint(t *testing.T) {
	srv, _, _ := newServer(t)
	h := srv.Handler()
	rec, body := do(t, h, "GET", "/api/v1/targets", "", "")
	if rec.Code != 401 {
		t.Fatalf("want 401, got %d", rec.Code)
	}
	rec, body = do(t, h, "GET", "/api/v1/targets", "", testToken)
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "secret") || strings.Contains(raw, "app_id") {
		t.Fatalf("泄露敏感字段: %s", raw)
	}
	list, _ := body["targets"].([]any)
	if len(list) != 1 {
		t.Fatalf("targets = %v", body)
	}
}

func TestHealthz(t *testing.T) {
	srv, _, _ := newServer(t)
	h := srv.Handler()
	req := httptest.NewRequest("GET", "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("GET", "/readyz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("readyz %d", rec.Code)
	}
}

func TestAuthBruteForceBlock(t *testing.T) {
	srv, _, _ := newServer(t)
	h := srv.Handler()
	for i := 0; i < 20; i++ {
		do(t, h, "POST", "/api/v1/notify", `{"target":"c1","content":"x"}`, "nh_bad")
	}
	rec, body := do(t, h, "POST", "/api/v1/notify", `{"target":"c1","content":"x"}`, "nh_bad")
	if rec.Code != 429 || body["errcode"].(float64) != 5001 {
		t.Fatalf("want 429/5001, got %d %v", rec.Code, body)
	}
}
