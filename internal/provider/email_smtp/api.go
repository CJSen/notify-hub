package email_smtp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"notifyhub/internal/adapter"
)

// formReq 是检测/试发共用的表单快照，键名与 config.go 的 ParseConfig 一一对应。
// 编辑态密码留空时用 channel_id 从库里取回，避免把密钥回显到前端。
type formReq struct {
	Host          string `json:"host"`
	Port          string `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	From          string `json:"from"`
	FromName      string `json:"from_name"`
	To            string `json:"to"`
	Cc            string `json:"cc"`
	TLSMode       string `json:"tls_mode"`
	SubjectPrefix string `json:"subject_prefix"`
	Format        string `json:"format"`
	SkipVerify    bool   `json:"tls_skip_verify"`
	ChannelID     string `json:"channel_id"`

	// 仅 /send-test 使用
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// resolve 把表单转成 Config，必要时补上库里保存的密码。
func (p *Plugin) resolve(r *http.Request, b formReq) Config {
	cfg := map[string]string{
		"host":            b.Host,
		"port":            b.Port,
		"username":        b.Username,
		"password":        b.Password,
		"from":            b.From,
		"from_name":       b.FromName,
		"to":              b.To,
		"cc":              b.Cc,
		"tls_mode":        b.TLSMode,
		"subject_prefix":  b.SubjectPrefix,
		"format":          b.Format,
		"tls_skip_verify": boolString(b.SkipVerify),
	}
	c := ParseConfig(cfg)
	if strings.TrimSpace(b.Password) == "" && strings.TrimSpace(b.ChannelID) != "" {
		if saved, err := p.channelConfig(r.Context(), strings.TrimSpace(b.ChannelID)); err == nil {
			c.Password = strings.TrimSpace(saved["password"])
		}
	}
	return c
}

// POST /probe → 连服务器、握手、登录（不发信）。
// 只校验连接相关字段，因此不用先填收件人就能验证账号密码。
func (p *Plugin) handleProbe(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b formReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	c := p.resolve(r, b)
	if err := validateTransport(c); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), connectTimeout*2)
	defer cancel()
	latency, err := probeSession(ctx, c)
	if err != nil {
		kit.Fail(w, http.StatusBadGateway, errorText(err))
		return
	}

	kit.OK(w, map[string]any{
		"ok":         true,
		"latency_ms": latency.Milliseconds(),
		"secure":     c.TLSMode != TLSNone,
		"tls_mode":   c.TLSMode,
		"auth":       c.Username != "",
		"host":       c.Addr(),
	})
}

// POST /send-test → 用当前表单里的配置直接发一封，用于保存前验证。
func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b formReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	c := p.resolve(r, b)
	if err := Validate(c); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	subject := strings.TrimSpace(b.Subject)
	if subject == "" {
		subject = "notify-hub 测试邮件"
	}
	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "这是一封来自 notify-hub 的测试邮件。\n\n收到它说明 SMTP 服务器、账号与收发件人配置都可用。\n发送时间：" +
			time.Now().Format("2006-01-02 15:04:05")
	}

	ctx, cancel := context.WithTimeout(r.Context(), sendTimeout+connectTimeout)
	defer cancel()
	// 用解析后的配置（含从库里补齐的密码）而不是原始表单。
	res, err := p.sender.Send(ctx, c.raw(), adapter.Message{Title: subject, Content: text})

	target := c.Addr() + " → " + strings.Join(c.To, ",")
	if err != nil {
		kit.Audit(r.Context(), "webui", "email_smtp.send.test", p.meta.ChannelType, target, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": errorText(err), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "email_smtp.send.test", p.meta.ChannelType, target, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// errorText 给界面看的人话：adapter.Error 的 Error() 会把分类与状态码一起拼进去，
// 直接抛给前端就成了「config: 认证失败… (code=535, http=0)」这种噪音。
// 审计与日志仍用 err.Error()，保留全部字段。
func errorText(err error) string {
	var ae *adapter.Error
	if errors.As(err, &ae) && strings.TrimSpace(ae.Msg) != "" {
		return ae.Msg
	}
	return err.Error()
}
