package slack

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// Sender 实现 adapter.Sender：按 send_mode 走 chat.postMessage 或 Incoming Webhook。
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

// RateKey 按目标分桶：Bot 模式按频道，Webhook 模式按 webhook 地址
// （一个 webhook 只绑一个频道，两者等价）。
func (s *Sender) RateKey(cfg map[string]string) string {
	c := ParseConfig(cfg)
	if c.Mode == ModeWebhook {
		return c.WebhookURL
	}
	return c.Channel
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// Send 投递一条纯文本消息。
//
// Slack 的 chat.postMessage 没有幂等键，重复投递会真的多一条，因此这里不做自动重试，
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
		return res, adapter.NewError(adapter.ErrContent, 0, "", "消息内容为空，Slack 不接受空消息")
	}

	api := newAPI(s.env, c.BotToken)
	if c.Mode == ModeWebhook {
		if err := api.postWebhook(ctx, c.WebhookURL, text); err != nil {
			return res, classify(err)
		}
		return res, nil // Webhook 不返回消息 ID
	}

	ts, err := api.postMessage(ctx, c.Channel, text)
	if err != nil {
		return res, classify(err)
	}
	res.PlatformMsgID = ts
	return res, nil
}

// 可退避重试的上游错误：限流与 Slack 侧抖动。
var retryCodes = map[string]bool{
	"ratelimited":         true,
	"rate_limited":        true,
	"internal_error":      true,
	"fatal_error":         true,
	"service_unavailable": true,
	"request_timeout":     true,
}

// 需要管理员改配置 / 开权限的错误：重试无用。
var configCodes = map[string]bool{
	"invalid_auth":           true,
	"not_authed":             true,
	"token_revoked":          true,
	"token_expired":          true,
	"invalid_token":          true,
	"account_inactive":       true,
	"missing_scope":          true,
	"not_allowed_token_type": true,
	"ekm_access_denied":      true,
	"org_login_required":     true,
	"not_in_channel":         true, // 机器人没被邀请进频道
	"restricted_action":      true,
	"is_bot":                 true,
	// 应用没开 Messages Tab：私聊整条路都走不通，必须去 App Home 打开。
	"messages_tab_disabled":          true,
	"messages_tab_read_only_enabled": true,
}

// 目标不存在或不可用的错误。
var invalidCodes = map[string]bool{
	"channel_not_found":   true,
	"user_not_found":      true,
	"channel_is_archived": true,
	"is_archived":         true,
	"cannot_dm_bot":       true,
	"no_channel":          true,
}

// 内容被拒的错误。
var contentCodes = map[string]bool{
	"msg_too_long":      true,
	"no_text":           true,
	"invalid_blocks":    true,
	"invalid_payload":   true,
	"invalid_arguments": true,
}

// hints 把高频错误翻成能直接照做的中文，其余保留上游原文。
var hints = map[string]string{
	"invalid_auth":                   "Bot Token 无效（Slack 应用「OAuth & Permissions」里重新安装以刷新 Token）",
	"not_authed":                     "缺少 Bot Token",
	"token_revoked":                  "Bot Token 已被撤销（重新安装应用到工作区）",
	"token_expired":                  "Bot Token 已过期（重新安装应用到工作区）",
	"invalid_token":                  "Bot Token 无效",
	"account_inactive":               "机器人所属账号已停用",
	"missing_scope":                  "机器人缺少权限：发频道要 chat:write，发私聊还要 im:write（「OAuth & Permissions」→ Scopes 里添加后重新安装）",
	"not_in_channel":                 "机器人不在该频道：先在频道里 /invite @你的机器人，或改用 Incoming Webhook 模式",
	"channel_not_found":              "频道不存在或机器人无权访问（私密频道需要先把机器人邀请进去）",
	"is_archived":                    "该频道已归档，无法发送消息",
	"msg_too_long":                   "消息超出 Slack 长度上限",
	"invalid_payload":                "请求体被 Slack 拒绝（webhook 地址可能填错或已被撤销）",
	"messages_tab_disabled":          "应用没开「Messages Tab」，机器人无法进入私聊：Slack 应用 → App Home → Show Tabs → 勾上 Messages Tab（可再勾「允许用户从消息标签发消息」）→ 保存后重试",
	"messages_tab_read_only_enabled": "应用的 Messages Tab 是只读模式：在 App Home → Show Tabs 里取消只读，机器人才能主动发私聊",
}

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
	code := strings.ToLower(ae.Code)
	msg := hintFor(code)

	switch {
	case ae.Status == http.StatusTooManyRequests || ae.Status >= 500 || retryCodes[code]:
		e := adapter.NewError(adapter.ErrRetryable, ae.Status, code, msg)
		e.RetryAfter = ae.RetryAfter
		return e
	case configCodes[code]:
		return adapter.NewError(adapter.ErrConfig, ae.Status, code, msg)
	case contentCodes[code]:
		return adapter.NewError(adapter.ErrContent, ae.Status, code, msg)
	case invalidCodes[code]:
		return adapter.NewError(adapter.ErrInvalid, ae.Status, code, msg)
	default:
		// 未知错误码按「不可重试」处理：宁可让运维看到失败，也不重复打扰用户。
		return adapter.NewError(adapter.ErrInvalid, ae.Status, code, msg)
	}
}

func hintFor(code string) string {
	if h, ok := hints[code]; ok {
		return h
	}
	return "Slack 拒绝了请求：" + code
}
