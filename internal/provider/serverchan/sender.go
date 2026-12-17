package serverchan

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const maxRespBody = 16 << 10

// Sender 实现 adapter.Sender：把消息以表单 POST 到 Server酱 的 .send 接口。
type Sender struct {
	env         *contract.Env
	channelType string
}

// newSender 的通道类型来自 meta.json（缺省等于插件名）。
func newSender(env *contract.Env, channelType string) *Sender {
	if channelType == "" {
		channelType = "serverchan"
	}
	return &Sender{env: env, channelType: channelType}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按 SendKey 分桶：同一 SendKey 共享一个令牌桶。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).SendKey
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// Send 组装 title / desp、POST 表单到对应版本的接口，并按 JSON 业务码归类错误。
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	if strings.TrimSpace(msg.Title) == "" && strings.TrimSpace(msg.Content) == "" && strings.TrimSpace(msg.Link) == "" {
		return res, adapter.NewError(adapter.ErrContent, 0, "", "消息内容为空，Server酱不接受空通知")
	}

	title, desp, truncated := render(msg)
	res.Truncated = truncated

	endpoint, ok := endpointFor(c.SendKey)
	if !ok {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", "send_key 形态不正确，无法确定 Server酱接口")
	}
	ver, _, _ := detectKey(c.SendKey)

	form := url.Values{}
	form.Set("title", title)
	if desp != "" {
		form.Set("desp", desp)
	}
	if c.Short != "" {
		form.Set("short", c.Short)
	}
	switch ver {
	case keySC3, keyMax:
		if c.Tags != "" {
			form.Set("tags", c.Tags)
		}
	case keyTurbo:
		if c.Channel != "" {
			form.Set("channel", c.Channel)
		}
		if c.OpenID != "" {
			form.Set("openid", c.OpenID)
		}
		if c.NoIP != "" {
			form.Set("noip", "1")
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return res, adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return res, adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Server酱: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	msgID, err := handleResponse(resp.StatusCode, raw)
	if err != nil {
		return res, err
	}
	res.PlatformMsgID = msgID
	return res, nil
}

// client 优先用主程序注入的共享 HTTP 客户端（统一超时与代理）。
func (s *Sender) client() *http.Client {
	if s.env != nil && s.env.HTTP != nil {
		return s.env.HTTP
	}
	return http.DefaultClient
}

// render 组装 title 与 desp：title 取消息标题（无标题时取正文首行的前 32 字符），
// desp 为正文 + 末尾 link，按平台上限（rune 数与字节数双重）截断。
func render(msg adapter.Message) (title, desp string, truncated bool) {
	content := msg.Content
	if msg.Link != "" {
		if content != "" {
			content += "\n\n"
		}
		content += msg.Link
	}
	desp, truncated = adapter.Truncate(content, maxChars, msg.Link != "")
	if clipped, cut := clipBytes(desp, maxDespBytes, msg.Link != ""); cut {
		desp, truncated = clipped, true
	}
	title = titleOf(msg.Title, msg.Content)
	if strings.TrimSpace(desp) == "" && strings.TrimSpace(msg.Title) != "" {
		// Server酱 title 必填、desp 可选；只有标题时不必重复塞进正文
		desp = ""
	}
	return title, desp, truncated
}

// clipBytes 按字节上限截断并在 rune 边界回退，避免把多字节字符切成半个。
func clipBytes(s string, max int, hasLink bool) (string, bool) {
	if max <= 0 || len(s) <= max {
		return s, false
	}
	suffix := "…（内容已截断）"
	if hasLink {
		suffix = "…"
	}
	keep := max - len(suffix)
	if keep < 0 {
		keep = 0
	}
	for keep > 0 && !utf8.RuneStart(s[keep]) {
		keep--
	}
	return s[:keep] + suffix, true
}

// titleOf 归一化标题：不能含换行，最长 32 字符；缺省从正文首行提取，仍为空则用默认标题。
func titleOf(rawTitle, content string) string {
	t := strings.TrimSpace(rawTitle)
	if t == "" {
		for _, line := range strings.Split(content, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				t = s
				break
			}
		}
	}
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		t = "notify-hub 通知"
	}
	return clipRunes(t, titleMaxRunes)
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// scData 是 Server酱³ 响应 data 块（推送阶段错误与 pushid / readkey）。
// Turbo 的 data 可能是字符串或缺失，所以外层用 RawMessage 容错。
type scData struct {
	PushID  string `json:"pushid"`
	ReadKey string `json:"readkey"`
	Errno   int    `json:"errno"`
	Error   string `json:"error"`
}

// scResp 同时覆盖 Server酱³（code/message/data）与 Turbo（errno/errmsg）。
type scResp struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Errno   *int            `json:"errno"`
	Errmsg  string          `json:"errmsg"`
	Data    json.RawMessage `json:"data"`
}

// handleResponse 解析返回包：Server酱成功时 code=0（Turbo 为 errno=0），
// 失败常以 HTTP 200 + 非 0 业务码返回，所以不能只看 HTTP 状态。
// 注意：Server酱³ 成功时 data.errno=0 但 data.error 可能是 "SUCCESS" 等文本，
// 是否失败以 errno 数值为准，不能把非空的 data.error 当作错误。
func handleResponse(status int, raw []byte) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	sr := scResp{}
	parsed := false
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &sr); err == nil {
			parsed = true
		}
	}
	if !parsed {
		if status >= 200 && status < 300 {
			return "", adapter.NewError(adapter.ErrInvalid, status, "", "Server酱返回内容无法解析："+snippet(string(trimmed)))
		}
		return "", classifyHTTP(status, snippet(string(trimmed)))
	}

	var data scData
	if len(sr.Data) > 0 && sr.Data[0] == '{' {
		_ = json.Unmarshal(sr.Data, &data)
	}

	if sr.Code != nil {
		if code := *sr.Code; code != 0 {
			return "", classifyFailure(status, code, joinMsg(sr.Message, data.Error))
		}
		if data.Errno != 0 {
			return "", classifyFailure(status, data.Errno, joinMsg(sr.Message, data.Error))
		}
		if status < 200 || status >= 300 {
			return "", classifyHTTP(status, strings.TrimSpace(sr.Message))
		}
		return strings.TrimSpace(data.PushID), nil
	}
	if sr.Errno != nil {
		if code := *sr.Errno; code != 0 {
			return "", classifyFailure(status, code, strings.TrimSpace(sr.Errmsg))
		}
		if status < 200 || status >= 300 {
			return "", classifyHTTP(status, strings.TrimSpace(sr.Errmsg))
		}
		return "", nil
	}
	if status < 200 || status >= 300 {
		return "", classifyHTTP(status, strings.TrimSpace(sr.Message))
	}
	return "", adapter.NewError(adapter.ErrInvalid, status, "", "Server酱返回缺少 code / errno 字段："+snippet(string(trimmed)))
}

func classifyHTTP(status int, msg string) error {
	m := fallbackMsg(msg, "Server酱返回 HTTP "+strconv.Itoa(status))
	switch {
	case status == http.StatusTooManyRequests || status >= 500:
		return adapter.NewError(adapter.ErrRetryable, status, "", m)
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return adapter.NewError(adapter.ErrConfig, status, "", "Server酱鉴权失败或 SendKey 无效："+m)
	case status == http.StatusNotFound:
		return adapter.NewError(adapter.ErrConfig, status, "", "Server酱接口不存在（检查 SendKey 是否完整、是否混用了 Server酱³ 与 Turbo 的 Key）："+m)
	default:
		return adapter.NewError(adapter.ErrInvalid, status, "", "Server酱拒绝了请求："+m)
	}
}

func classifyFailure(status, code int, msg string) error {
	low := strings.ToLower(msg)
	codeText := codeStr(code)
	switch {
	// 只有 HTTP 语义的 5xx（500-599）或 429 才算可重试；Server酱的业务码是 40001/40002
	// 这类五位数，不能被 code >= 500 误判成服务端故障。
	case status == http.StatusTooManyRequests || status >= 500 || code == http.StatusTooManyRequests ||
		(code >= 500 && code < 600) ||
		strings.Contains(low, "频繁") || strings.Contains(low, "too many") || strings.Contains(low, "rate limit") || strings.Contains(low, "freq"):
		return adapter.NewError(adapter.ErrRetryable, status, codeText, fallbackMsg(msg, "Server酱服务暂时不可用或触发限流"))
	case code == 40001:
		if strings.Contains(low, "超过") || strings.Contains(low, "次数") || strings.Contains(low, "额度") ||
			strings.Contains(low, "quota") || strings.Contains(low, "limit") {
			return adapter.NewError(adapter.ErrConfig, status, codeText,
				"Server酱发送额度已用完或触发每日上限（免费版每天 5 条），请到 Server酱 查看额度："+msg)
		}
		return adapter.NewError(adapter.ErrConfig, status, codeText,
			"SendKey 无效或已失效，请到 Server酱 的 SendKey 页面重新复制："+msg)
	case strings.Contains(low, "sendkey") || strings.Contains(low, "send key") || strings.Contains(low, "invalid key") || strings.Contains(low, "unauthorized"):
		return adapter.NewError(adapter.ErrConfig, status, codeText,
			"SendKey 无效或已失效，请到 Server酱 的 SendKey 页面重新复制："+msg)
	default:
		return adapter.NewError(adapter.ErrInvalid, status, codeText, "Server酱拒绝了请求："+msg)
	}
}

func codeStr(code int) string {
	if code == 0 {
		return ""
	}
	return strconv.Itoa(code)
}

func joinMsg(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "；")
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
