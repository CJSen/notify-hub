package bark

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const maxRespBody = 16 << 10

// Sender 实现 adapter.Sender：把消息 POST 到 Bark 服务的 /push 接口。
type Sender struct {
	env         *contract.Env
	channelType string
}

// newSender 的通道类型来自 meta.json（缺省等于插件名）。
func newSender(env *contract.Env, channelType string) *Sender {
	if channelType == "" {
		channelType = "bark"
	}
	return &Sender{env: env, channelType: channelType}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按 device_key 分桶：同一设备的通知共享一个令牌桶。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).DeviceKey
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// pushPayload 是 Bark POST /push 的请求体。
type pushPayload struct {
	DeviceKey string `json:"device_key"`
	Title     string `json:"title,omitempty"`
	Body      string `json:"body"`
	Sound     string `json:"sound,omitempty"`
	Group     string `json:"group,omitempty"`
	Level     string `json:"level,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Send 组装报文、POST 到 /push，并按 HTTP 状态与响应体里的 code 归类错误。
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	title, text, truncated := render(msg)
	res.Truncated = truncated
	if strings.TrimSpace(text) == "" {
		return res, adapter.NewError(adapter.ErrContent, 0, "", "消息内容为空，Bark 不接受空通知")
	}

	link := strings.TrimSpace(msg.Link)
	if link == "" {
		link = c.URL
	}
	body, err := json.Marshal(pushPayload{
		DeviceKey: c.DeviceKey,
		Title:     title,
		Body:      text,
		Sound:     c.Sound,
		Group:     c.Group,
		Level:     c.Level,
		URL:       link,
	})
	if err != nil {
		return res, adapter.NewError(adapter.ErrInvalid, 0, "", "请求体序列化失败: "+err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pushEndpoint(c.ServerURL), bytes.NewReader(body))
	if err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return res, adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return res, adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Bark 服务: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	if err := classifyResponse(resp.StatusCode, raw); err != nil {
		return res, err
	}
	return res, nil
}

// client 优先用主程序注入的共享 HTTP 客户端（统一超时与代理）。
func (s *Sender) client() *http.Client {
	if s.env != nil && s.env.HTTP != nil {
		return s.env.HTTP
	}
	return http.DefaultClient
}

// render 拆分标题与正文：title 原生给 Bark 的 title 字段，正文 = content + 末尾 link。
// 没有正文但有标题时，把标题移进正文，避免同一条文案在标题和正文各出现一次。
func render(msg adapter.Message) (title, body string, truncated bool) {
	title = clipTitle(msg.Title)
	content := msg.Content
	if msg.Link != "" {
		if content != "" {
			content += "\n\n"
		}
		content += msg.Link
	}
	body, truncated = adapter.Truncate(content, maxChars, msg.Link != "")
	if strings.TrimSpace(body) == "" && title != "" {
		body, title = title, ""
	}
	return title, body, truncated
}

// clipTitle 折叠空白并把标题压到 120 字符内（iOS 横幅本身也会截断超长标题）。
func clipTitle(s string) string {
	t := strings.Join(strings.Fields(s), " ")
	r := []rune(t)
	if len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return t
}

// pushResp 是 Bark 的统一响应包：成功时 HTTP 200 且 code=200。
type pushResp struct {
	Code      *int   `json:"code"`
	Message   string `json:"message"`
	Timestamp int64  `json:"timestamp"`
}

// classifyResponse 把 Bark 的 HTTP 状态与 JSON code 折成引擎认识的错误分类。
// 参数错误在响应体里（HTTP 400 + {"code":400,"message":"..."}），失败原因多为 device_key 无效。
func classifyResponse(status int, raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	pr := pushResp{}
	parsed := false
	if trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &pr); err == nil {
			parsed = true
		}
	}
	code := 0
	msg := ""
	if parsed {
		if pr.Code != nil {
			code = *pr.Code
		}
		msg = strings.TrimSpace(pr.Message)
	}

	if status >= 200 && status < 300 {
		if trimmed == "" {
			return nil // 部分自建版本只回 200 空体
		}
		if !parsed {
			return adapter.NewError(adapter.ErrInvalid, status, "", "Bark 返回内容无法解析："+snippet(trimmed))
		}
		if pr.Code == nil || code == 200 || code == 0 {
			return nil
		}
		return classifyFailure(status, code, msg)
	}
	if parsed && (code != 0 || msg != "") {
		return classifyFailure(status, code, msg)
	}
	return classifyFailure(status, 0, snippet(trimmed))
}

func classifyFailure(status, code int, msg string) error {
	low := strings.ToLower(msg)
	switch {
	case status == http.StatusTooManyRequests || status >= 500 || code >= 500:
		return adapter.NewError(adapter.ErrRetryable, status, codeStr(code), fallbackMsg(msg, "Bark 服务暂时不可用或触发限流"))
	case strings.Contains(low, "too long") || strings.Contains(low, "too large") ||
		strings.Contains(low, "payload") || strings.Contains(low, "length") || strings.Contains(low, "长度"):
		return adapter.NewError(adapter.ErrContent, status, codeStr(code), "Bark 拒绝内容："+fallbackMsg(msg, "内容过长"))
	case status == http.StatusUnauthorized || status == http.StatusForbidden || code == 401 || code == 403:
		return adapter.NewError(adapter.ErrConfig, status, codeStr(code),
			"Bark 服务鉴权失败（当前插件不支持自建服务的 Basic Auth）："+fallbackMsg(msg, "unauthorized"))
	case status == http.StatusNotFound || code == 404:
		return adapter.NewError(adapter.ErrConfig, status, codeStr(code),
			"Bark 服务地址或 /push 路径不存在（检查 server_url，官方服务用 https://api.day.app）："+fallbackMsg(msg, "not found"))
	case status == http.StatusBadRequest || code == 400:
		if strings.Contains(low, "device") || strings.Contains(low, "token") || strings.Contains(low, "key") {
			return adapter.NewError(adapter.ErrConfig, status, codeStr(code),
				"device_key 无效或设备未在 Bark 注册，请在 Bark App 里重新复制推送地址："+fallbackMsg(msg, "invalid device_key"))
		}
		return adapter.NewError(adapter.ErrInvalid, status, codeStr(code), "Bark 拒绝了请求："+fallbackMsg(msg, "bad request"))
	default:
		return adapter.NewError(adapter.ErrInvalid, status, codeStr(code), "Bark 拒绝了请求："+fallbackMsg(msg, "unknown error"))
	}
}

func codeStr(code int) string {
	if code == 0 {
		return ""
	}
	return strconv.Itoa(code)
}

func fallbackMsg(msg, def string) string {
	if strings.TrimSpace(msg) == "" {
		return def
	}
	return msg
}

// snippet 把响应裁成可落库的一小段，避免把整页 HTML 写进 error_msg。
func snippet(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "上游返回错误状态"
	}
	r := []rune(s)
	if len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}
