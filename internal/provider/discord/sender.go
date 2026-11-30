package discord

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// Sender 实现 adapter.Sender：以 Bot 身份把文本投递到 Discord 频道 / 私聊。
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

// RateKey 按频道分桶：Discord 的频控是按频道计的，不同频道互不影响。
func (s *Sender) RateKey(cfg map[string]string) string {
	return ParseConfig(cfg).ChannelID
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// Send 调 POST /channels/{id}/messages。
//
// Discord 没有幂等键，重复投递会真的多一条消息，所以这里不做自动重试，
// 是否重试交给引擎按 classify 的分类决定。
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	text, truncated := adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
	res.Truncated = truncated
	if strings.TrimSpace(text) == "" {
		return res, adapter.NewError(adapter.ErrContent, 0, "", "消息内容为空，Discord 不接受空消息")
	}

	id, err := newAPI(s.env, c.BotToken).sendMessage(ctx, c.ChannelID, text, c.DisableMentions)
	if err != nil {
		return res, classify(err)
	}
	res.PlatformMsgID = id
	return res, nil
}

// Discord 的业务错误码（docs.discord.com/developers/topics/opcodes-and-status-codes）。
const (
	codeUnknownChannel     = 10003
	codeUnknownGuild       = 10004
	codeUnknownUser        = 10013
	codeMissingAccess      = 50001
	codeInvalidFormBody    = 50035
	codeCannotSendToUser   = 50007
	codeMissingPermissions = 50013
)

// classify 把上游错误翻译成引擎认识的四档，决定是否重试。
func classify(err error) error {
	if err == nil {
		return nil
	}
	// 网络 / 超时在 api.go 里已归一成 adapter.Error，原样返回。
	var ade *adapter.Error
	if errors.As(err, &ade) {
		return ade
	}
	ae := asAPIError(err)
	if ae == nil {
		return adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
	}
	switch {
	case ae.Status == http.StatusTooManyRequests:
		e := adapter.NewError(adapter.ErrRetryable, ae.Status, "rate_limited", "触发 Discord 频控，稍后重试："+ae.Msg)
		e.RetryAfter = ae.RetryAfter
		return e
	case ae.Status == http.StatusUnauthorized:
		return adapter.NewError(adapter.ErrConfig, ae.Status, "invalid_token",
			"Bot Token 无效或已被重置（开发者后台 Bot 页签可 Reset Token）")
	case ae.Status == http.StatusForbidden:
		return classifyForbidden(ae)
	case ae.Status == http.StatusNotFound:
		switch ae.Code {
		case codeUnknownChannel, codeUnknownGuild:
			return adapter.NewError(adapter.ErrInvalid, ae.Status, "unknown_channel",
				"频道不存在，或机器人已不在该服务器："+ae.Msg)
		case codeUnknownUser:
			return adapter.NewError(adapter.ErrInvalid, ae.Status, "unknown_user",
				"私聊对象不存在，对方需要先与机器人建立会话："+ae.Msg)
		}
		return adapter.NewError(adapter.ErrInvalid, ae.Status, "not_found", ae.Msg)
	case ae.Status == http.StatusBadRequest:
		if ae.Code == codeInvalidFormBody {
			return adapter.NewError(adapter.ErrContent, ae.Status, "invalid_form_body",
				"消息内容被 Discord 拒绝："+ae.Msg)
		}
		return adapter.NewError(adapter.ErrInvalid, ae.Status, "bad_request", ae.Msg)
	case ae.Status >= 500:
		return adapter.NewError(adapter.ErrRetryable, ae.Status, "server_error", ae.Msg)
	default:
		return adapter.NewError(adapter.ErrInvalid, ae.Status, "", ae.Msg)
	}
}

// classifyForbidden 区分「凭据/权限不足」与「目标不可用」：
// 前者要管理员去改配置（不重试），后者重试也没用。
func classifyForbidden(ae *apiError) error {
	switch ae.Code {
	case codeCannotSendToUser:
		return adapter.NewError(adapter.ErrInvalid, ae.Status, "dm_closed",
			"对方关闭了来自服务器成员的私聊，或与机器人没有共同服务器："+ae.Msg)
	case codeMissingAccess:
		return adapter.NewError(adapter.ErrConfig, ae.Status, "missing_access",
			"机器人无权访问该频道：请把机器人邀请进服务器，并在频道权限里授予「查看频道 / 发送消息」")
	case codeMissingPermissions:
		return adapter.NewError(adapter.ErrConfig, ae.Status, "missing_permissions",
			"机器人在该频道缺少「发送消息」权限："+ae.Msg)
	}
	return adapter.NewError(adapter.ErrConfig, ae.Status, "forbidden",
		"权限不足："+ae.Msg)
}
