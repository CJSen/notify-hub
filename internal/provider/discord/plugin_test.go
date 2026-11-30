package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// 测试用 token：形态合法（≥30 字符）即可，真实有效性由 /bot/check 决定。
const testToken = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GAbCdE.abcdefghijklmnopqrstuvwxyz12"

// 锁住契约最容易写错的点：New 非空、Name 与 Metadata.Name 一致、生命周期可调用、
// 并且必须实现 SenderProvider —— 否则通道类型下拉里看不到它。
func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "discord" {
		t.Fatalf("Name() = %q，期望 %q（应来自 meta.json）", got, "discord")
	}
	if got := p.Metadata().Name; got != p.Name() {
		t.Fatalf("Metadata().Name = %q 与 Name() = %q 不一致", got, p.Name())
	}
	sp, ok := p.(contract.SenderProvider)
	if !ok || sp.Sender() == nil {
		t.Fatal("未实现 SenderProvider，插件不会出现在新增通道的类型下拉里")
	}
	if got := sp.Sender().Type(); got != "discord_bot" {
		t.Fatalf("Sender().Type() = %q，期望 discord_bot（来自 meta.json 的 channel_type）", got)
	}
	if _, ok := p.(contract.AdminProvider); !ok {
		t.Fatal("未实现 AdminProvider，主控「新增通道」里看不到本插件")
	}
	if err := p.Init(context.Background()); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

// 密钥声明必须存在：漏了它，自定义密钥名会被当作普通配置明文回填。
func TestSecretFields(t *testing.T) {
	sf, ok := New(nil).(contract.SecretFieldsProvider)
	if !ok {
		t.Fatal("未实现 SecretFieldsProvider，密钥字段会被明文回填")
	}
	keys := sf.SecretFields()
	if len(keys) != 1 || keys[0] != "bot_token" {
		t.Fatalf("SecretFields() = %v，期望 [bot_token]", keys)
	}
}

func TestValidate(t *testing.T) {
	valid := map[string]string{
		"bot_token":  testToken,
		"channel_id": "1234567890123456789",
	}
	cases := []struct {
		name string
		cfg  map[string]string
		want bool
	}{
		{"完整配置", valid, true},
		{"容忍 Bot 前缀", map[string]string{"bot_token": "Bot " + testToken, "channel_id": "1234567890123456789"}, true},
		{"缺 token", map[string]string{"channel_id": "1234567890123456789"}, false},
		{"token 过短", map[string]string{"bot_token": "abc", "channel_id": "1234567890123456789"}, false},
		{"缺 channel_id", map[string]string{"bot_token": testToken}, false},
		{"channel_id 非数字", map[string]string{"bot_token": testToken, "channel_id": "#general"}, false},
		{"空配置", map[string]string{}, false},
	}
	s := newSender(nil, "discord_bot")
	for _, c := range cases {
		if got := s.Validate(c.cfg) == nil; got != c.want {
			t.Errorf("%s: Validate(%v) 通过=%v，期望 %v", c.name, c.cfg, got, c.want)
		}
	}
}

// 用本地服务冒充 Discord REST，验证真实投递链路、鉴权头与报文。
func TestSend(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1412345678901234567","channel_id":"1234567890123456789"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_DISCORD_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "discord_bot")
	res, err := s.Send(context.Background(), map[string]string{
		"bot_token":  testToken,
		"channel_id": "1234567890123456789",
	}, adapter.Message{Title: "标题", Content: "正文", Link: "https://example.com"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "1412345678901234567" {
		t.Errorf("PlatformMsgID = %q", res.PlatformMsgID)
	}
	if res.Truncated {
		t.Error("短文本不应被标记为截断")
	}
	if gotPath != "/channels/1234567890123456789/messages" {
		t.Errorf("请求路径 = %q", gotPath)
	}
	if gotAuth != "Bot "+testToken {
		t.Errorf("Authorization = %q，期望 Bot <token>", gotAuth)
	}
	content, _ := gotBody["content"].(string)
	if !strings.Contains(content, "标题") || !strings.Contains(content, "正文") || !strings.Contains(content, "https://example.com") {
		t.Errorf("上游收到的 content = %q", content)
	}
	// 默认静音 @everyone
	if _, ok := gotBody["allowed_mentions"]; !ok {
		t.Error("默认应带 allowed_mentions（禁用 @everyone），实际没有")
	}
}

func TestSendOpenMentions(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = w.Write([]byte(`{"id":"1"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_DISCORD_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "discord_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"bot_token": testToken, "channel_id": "1234567890123456789", "disable_mentions": "false",
	}, adapter.Message{Content: "@everyone 上线了"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if _, ok := gotBody["allowed_mentions"]; ok {
		t.Error("关闭静音时不应携带 allowed_mentions")
	}
}

func TestSendErrorKind(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"5xx 可重试", http.StatusBadGateway, `{"message":"bad gateway"}`, adapter.ErrRetryable},
		{"429 可重试", http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":0.25}`, adapter.ErrRetryable},
		{"401 凭据错", http.StatusUnauthorized, `{"code":0,"message":"401: Unauthorized"}`, adapter.ErrConfig},
		{"403 缺权限", http.StatusForbidden, `{"code":50013,"message":"Missing Permissions"}`, adapter.ErrConfig},
		{"404 频道不存在", http.StatusNotFound, `{"code":10003,"message":"Unknown Channel"}`, adapter.ErrInvalid},
		{"400 内容被拒", http.StatusBadRequest, `{"code":50035,"message":"Invalid Form Body"}`, adapter.ErrContent},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		t.Setenv("NH_DISCORD_API_BASE", srv.URL)
		s := newSender(&contract.Env{HTTP: srv.Client()}, "discord_bot")
		_, err := s.Send(context.Background(), map[string]string{
			"bot_token": testToken, "channel_id": "1234567890123456789",
		}, adapter.Message{Content: "x"})
		srv.Close()
		if err == nil {
			t.Fatalf("%s: 期望返回错误", c.name)
		}
		if !errors.Is(err, c.want) {
			t.Errorf("%s: 错误分类 = %v，期望 %v", c.name, err, c.want)
		}
	}
}

// 429 的退避值要能被引擎读到，否则会立刻重试继续被打回。
func TestRateLimitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"rate limited","retry_after":3}`))
	}))
	defer srv.Close()
	t.Setenv("NH_DISCORD_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "discord_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"bot_token": testToken, "channel_id": "1234567890123456789",
	}, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("期望返回错误")
	}
	if d := adapter.RetryAfterOf(err); d.Seconds() < 3 {
		t.Errorf("RetryAfter = %v，期望 ≥3s", d)
	}
}
