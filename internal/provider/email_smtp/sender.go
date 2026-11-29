package email_smtp

import (
	"context"
	"net/mail"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// Sender 实现 adapter.Sender：把 title 变成 Subject、content 变成正文。
type Sender struct {
	env         *contract.Env
	channelType string
}

// newSender 的通道类型来自 meta.json（缺省等于插件名）。
func newSender(env *contract.Env, channelType string) *Sender {
	if channelType == "" {
		channelType = ChannelType
	}
	return &Sender{env: env, channelType: channelType}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按「服务器 + 发件人」分桶：同一发件账号共享配额。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).RateKey()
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

	from, err := c.fromAddress()
	if err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	rcpts, err := c.rcptAddrs()
	if err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	to, cc := splitAddrs(c.To, c.Cc)

	subject := buildSubject(c, msg)
	text, truncated := buildBody(msg)
	res.Truncated = truncated

	out := outbound{
		From:    from,
		To:      to,
		Cc:      cc,
		Subject: subject,
		Text:    text,
		TraceID: msg.ID,
	}
	if c.Format == FormatHTML {
		out.HTML = renderHTML(text, msg.Link)
	}

	id, err := sendMessage(ctx, c, out, rcpts)
	if err != nil {
		return res, err
	}
	// Message-ID 是本端生成的，严格说不是「平台返回的 id」，
	// 但它能唯一标识这封邮件，排查时比空值有用得多。
	res.PlatformMsgID = id
	return res, nil
}

// buildSubject 按 PRD 8.7：Subject = prefix + title；
// 没有 title 时取 content 首行前 30 字（首行本身很短时就是首行）。
func buildSubject(c Config, msg adapter.Message) string {
	base := strings.TrimSpace(sanitizeHeader(msg.Title))
	if base == "" {
		base = firstLine(msg.Content, 30)
	}
	if base == "" {
		base = "notify-hub 通知"
	}
	return strings.TrimSpace(sanitizeHeader(c.SubjectPrefix + base))
}

// buildBody 组装正文：content + 空行 + link，不含 title 行（title 已经在 Subject 里）。
func buildBody(msg adapter.Message) (string, bool) {
	body := msg.Content
	if msg.Link != "" {
		body = strings.TrimRight(body, "\n") + "\n\n" + msg.Link
	}
	return adapter.Truncate(body, maxChars, msg.Link != "")
}

// firstLine 取首行并按 rune 截断，避免把半行/半个 emoji 塞进标题。
func firstLine(s string, limit int) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return strings.TrimSpace(string(r[:limit])) + "…"
}

// splitAddrs 把收件人/抄送解析成 *mail.Address；解析失败不可能发生
// （Validate 已逐个校验过），这里保持「已校验即合法」的语义。
func splitAddrs(to, cc []string) ([]*mail.Address, []*mail.Address) {
	parse := func(list []string) []*mail.Address {
		out := make([]*mail.Address, 0, len(list))
		for _, raw := range list {
			if a, err := mail.ParseAddress(raw); err == nil {
				out = append(out, a)
			}
		}
		return out
	}
	return parse(to), parse(cc)
}
