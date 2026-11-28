package provider_demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// maxChars / ratePM 是发送端的硬约束（平台上限），与通道配置无关。
	maxChars = 2000
	ratePM   = 20
)

// Sender 实现 adapter.Sender：把装配好的文本 POST 到任意 HTTP 端点。
// 它不依赖任何第三方平台，因此可以直接用于联调与端到端验证。
type Sender struct {
	env         *contract.Env
	channelType string
}

// newSender 的通道类型来自 meta.json（缺省等于插件名），
// 不再有第二处常量需要同步；改名后类型自动跟着走。
func newSender(env *contract.Env, channelType string) *Sender {
	return &Sender{env: env, channelType: channelType}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按目标地址分桶：同一个端点共享令牌桶，不同端点互不影响。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).URL
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	text, truncated := adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
	res.Truncated = truncated

	body, err := json.Marshal(map[string]string{
		"text":  text,
		"title": msg.Title,
		"link":  msg.Link,
	})
	if err != nil {
		return res, adapter.NewError(adapter.ErrInvalid, 0, "", err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	if c.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.AuthToken)
	}
	// 需要签名/时间戳的平台在这里加：HMAC(secret, timestamp+body) → 自定义头。
	// 需要先换 access_token 或扫码拿目标的，参考 provider/qq/discover.go 的异步流程。

	resp, err := s.client().Do(req)
	if err != nil {
		return res, adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return res, adapter.NewError(adapter.ErrRetryable, resp.StatusCode, "", errorSnippet(raw))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return res, adapter.NewError(adapter.ErrConfig, resp.StatusCode, "", errorSnippet(raw))
	case resp.StatusCode >= 400:
		return res, adapter.NewError(adapter.ErrInvalid, resp.StatusCode, "", errorSnippet(raw))
	}
	return res, nil
}

// client 优先用主程序注入的共享 HTTP 客户端（带统一超时与代理），
// 单元测试直接构造 Env 时回落默认客户端，避免空指针。
func (s *Sender) client() *http.Client {
	if s.env != nil && s.env.HTTP != nil {
		return s.env.HTTP
	}
	return http.DefaultClient
}

// errorSnippet 把上游响应裁成可落库的一小段，避免把整页 HTML 写进 error_msg。
func errorSnippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "上游返回错误状态"
	}
	r := []rune(s)
	if len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return fmt.Sprintf("上游拒绝：%s", s)
}
