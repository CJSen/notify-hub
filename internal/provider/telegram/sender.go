package telegram

import (
	"context"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// Sender 实现 adapter.Sender：把装配好的文本投递到 Telegram 会话。
type Sender struct {
	env         *contract.Env
	channelType string
}

// newSender 的通道类型来自 meta.json（缺省等于插件名），
// 不再由 sender 自己持有常量——改名/改类型只需改 meta 一处。
func newSender(env *contract.Env, channelType string) *Sender {
	if channelType == "" {
		channelType = ChannelType
	}
	return &Sender{env: env, channelType: channelType}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按 chat_id 分桶：Telegram 的频控是按会话计的。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).ChatID
}

func (s *Sender) Validate(cfg map[string]string) error {
	return validateConfig(ParseConfig(cfg))
}

func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	c := ParseConfig(cfg)
	res := adapter.Result{}
	if err := validateConfig(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	text, truncated := render(msg)
	res.Truncated = truncated

	id, err := newClient(s.env, c.BotToken).sendMessage(ctx, sendPayload{
		ChatID:         c.ChatID,
		Text:           text,
		ThreadID:       c.ThreadID,
		DisablePreview: c.DisablePreview,
	})
	if err != nil {
		return res, err
	}
	res.PlatformMsgID = strings.TrimSpace(id)
	return res, nil
}

// render 组装并截断文本（纯函数，便于单测）。
func render(msg adapter.Message) (string, bool) {
	return adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
}
