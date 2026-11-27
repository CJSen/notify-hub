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
	if got := sp.Sender().Type(); got != ChannelType {
		t.Fatalf("Sender().Type() = %q，期望 %q", got, ChannelType)
	}
	if err := p.Init(context.Background()); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

func TestValidate(t *testing.T) {
	s := newSender(nil)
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
	for _, c := range cases {
		err := s.Validate(c.cfg)
		if got := err == nil; got != c.want {
			t.Errorf("Validate(%v) err=%v，期望通过=%v", c.cfg, err, c.want)
		}
	}
}

// 用本地服务冒充 webhook，验证真实投递链路与错误分类。
func TestSend(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	env := &contract.Env{HTTP: srv.Client()}
	s := newSender(env)

	res, err := s.Send(context.Background(), map[string]string{"webhook_url": srv.URL}, adapter.Message{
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
		s := newSender(&contract.Env{HTTP: srv.Client()})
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
