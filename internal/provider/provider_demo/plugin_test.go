package provider_demo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// 锁住契约最容易写错的点：New 非空、Name 与 Metadata.Name 一致、生命周期可调用、
// 并且必须实现 SenderProvider —— 否则通道类型下拉里看不到它。
// 通道类型来自 meta.json，这里同时验证「缺省等于插件名」这条路径。
func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "provider_demo" {
		t.Fatalf("Name() = %q，期望 %q（应来自 meta.json）", got, "provider_demo")
	}
	if got := p.Metadata().Name; got != p.Name() {
		t.Fatalf("Metadata().Name = %q 与 Name() = %q 不一致", got, p.Name())
	}
	if got := p.Metadata().DisplayName; got == "" {
		t.Fatal("Metadata().DisplayName 为空，meta.json 的 display_name 未生效")
	}
	sp, ok := p.(contract.SenderProvider)
	if !ok || sp.Sender() == nil {
		t.Fatal("未实现 SenderProvider，插件不会出现在新增通道的类型下拉里")
	}
	// meta.json 未写 channel_type，应等于 name；类型写死在代码里说明复制改名后还会串号。
	if got := sp.Sender().Type(); got != p.Name() {
		t.Fatalf("Sender().Type() = %q，期望等于 name %q（meta.json 未声明 channel_type 时）", got, p.Name())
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
	if len(keys) == 0 {
		t.Fatal("SecretFields 为空")
	}
	for _, k := range keys {
		if k == "webhook_url" {
			t.Error("webhook_url 是凭证型地址但不是表单密钥，不应出现在 SecretFields")
		}
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		cfg  map[string]string
		want bool // true 表示应当通过
	}{
		{map[string]string{"webhook_url": "https://example.com/hook"}, true},
		{map[string]string{"webhook_url": "http://127.0.0.1:8080/hook"}, true},
		{map[string]string{"webhook_url": ""}, false},
		{map[string]string{}, false},
		{map[string]string{"webhook_url": "ftp://example.com"}, false},
	}
	s := newSender(nil, "provider_demo")
	for _, c := range cases {
		err := s.Validate(c.cfg)
		if got := err == nil; got != c.want {
			t.Errorf("Validate(%v) err=%v，期望通过=%v", c.cfg, err, c.want)
		}
	}
}

// 用本地服务冒充 webhook，验证真实投递链路、鉴权头与错误分类。
func TestSend(t *testing.T) {
	var got map[string]string
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		auth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	s := newSender(&contract.Env{HTTP: srv.Client()}, "provider_demo")
	res, err := s.Send(context.Background(), map[string]string{
		"webhook_url": srv.URL,
		"auth_token":  "secret-token",
	}, adapter.Message{
		Title: "标题", Content: "正文", Link: "https://example.com",
	})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.Truncated {
		t.Error("短文本不应被标记为截断")
	}
	if got["title"] != "标题" {
		t.Errorf("上游收到的 title = %q", got["title"])
	}
	if got["text"] == "" {
		t.Error("上游收到的 text 为空")
	}
	if auth != "Bearer secret-token" {
		t.Errorf("Authorization = %q，期望 Bearer secret-token", auth)
	}
}

func TestSendErrorKind(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusInternalServerError, adapter.ErrRetryable},
		{http.StatusTooManyRequests, adapter.ErrRetryable},
		{http.StatusUnauthorized, adapter.ErrConfig},
		{http.StatusNotFound, adapter.ErrInvalid},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
		}))
		s := newSender(&contract.Env{HTTP: srv.Client()}, "provider_demo")
		_, err := s.Send(context.Background(), map[string]string{"webhook_url": srv.URL}, adapter.Message{Content: "x"})
		srv.Close()
		if err == nil {
			t.Fatalf("status=%d 期望返回错误", c.status)
		}
		if !errors.Is(err, c.want) {
			t.Errorf("status=%d 错误分类 = %v，期望 %v", c.status, err, c.want)
		}
	}
}
