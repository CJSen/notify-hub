package slack

import (
	"errors"
	"strings"
)

// 通道常量（落库值，改动影响已有数据，勿随意修改）。
const (
	// ChannelType 是 channels.type 的取值。
	ChannelType = "slack_bot"

	// ModeBot 走 Web API chat.postMessage：需要一个装了 chat:write 权限的机器人。
	ModeBot = "bot"
	// ModeWebhook 走 Incoming Webhook：只需要一个 hooks.slack.com 地址。
	ModeWebhook = "webhook"

	// maxChars 是 Slack 单条消息的实用上限：超过 4000 字符客户端会折叠/截断，
	// 留一点余量交给 Truncate。
	maxChars = 3900
	// ratePM 是本地令牌桶速率：Slack 对同一频道约 1 条/秒，取 0.85 倍。
	ratePM = 50.0
)

// Config 是 Slack 通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	// Mode 决定用哪种方式投递：ModeBot（默认）或 ModeWebhook。
	Mode string
	// BotToken 是 xoxb- 开头的机器人 Token（敏感），仅 ModeBot 使用。
	BotToken string
	// Channel 是投递目标：频道 ID（C… / G…）、私聊频道 ID（D…）、
	// 用户 ID（U… / W…，会先开私聊再发）或频道名（#general）。仅 ModeBot 使用。
	Channel string
	// WebhookURL 是 Incoming Webhook 地址（凭证型地址），仅 ModeWebhook 使用。
	WebhookURL string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
// webhook_url 命中 internal/mask 的「凭证型地址」规则（可回填但审计打码），
// 因此不列在这里——列进来会被当成「留空即不修改」的密钥，反而改不了地址。
func SecretKeys() []string { return []string{"bot_token"} }

// ParseConfig 解析通道配置。
//
// send_mode 缺省时按「填了哪个凭据」推断：有 bot_token 走 Bot，否则有
// webhook_url 走 Webhook，都没有则回落 Bot 让 Validate 给出准确的缺参提示。
func ParseConfig(m map[string]string) Config {
	c := Config{
		Mode:       strings.ToLower(strings.TrimSpace(m["send_mode"])),
		BotToken:   strings.TrimSpace(m["bot_token"]),
		Channel:    strings.TrimSpace(m["channel"]),
		WebhookURL: strings.TrimSpace(m["webhook_url"]),
	}
	if c.Mode == "" {
		switch {
		case c.BotToken != "":
			c.Mode = ModeBot
		case c.WebhookURL != "":
			c.Mode = ModeWebhook
		default:
			c.Mode = ModeBot
		}
	}
	return c
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{"send_mode": ModeBot}
}

// Validate 只做形态校验：真正的可达性由 /bot/check 与一次真实投递决定。
func Validate(c Config) error {
	switch c.Mode {
	case ModeBot:
		if c.BotToken == "" {
			return errors.New("缺少必填参数 bot_token（xoxb- 开头）")
		}
		if !validBotToken(c.BotToken) {
			return errors.New("bot_token 形态不正确（应以 xoxb- 开头，在 Slack 应用「OAuth & Permissions」页获取）")
		}
		if c.Channel == "" {
			return errors.New("缺少必填参数 channel")
		}
		if strings.HasPrefix(c.Channel, "@") {
			return errors.New("channel 不支持 @用户名：Slack API 只认 ID，请在用户资料里「复制成员 ID」得到 U… 后填写")
		}
		if !validChannel(c.Channel) {
			return errors.New("channel 应填频道 ID（C0123ABCD）、用户 ID（U0123ABCD，发给私聊）或频道名（#general），不能含空格")
		}
	case ModeWebhook:
		if c.WebhookURL == "" {
			return errors.New("缺少必填参数 webhook_url")
		}
		u := strings.ToLower(c.WebhookURL)
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return errors.New("webhook_url 必须以 https:// 或 http:// 开头")
		}
	default:
		return errors.New("send_mode 只能是 bot 或 webhook")
	}
	return nil
}

// validBotToken 只做形态校验：xoxb- / xoxp- 前缀 + 足够长。
// 真正的有效性（scope、是否被撤销）由 auth.test 决定。
func validBotToken(v string) bool {
	return strings.HasPrefix(v, "xox") && len(v) >= 20 && !strings.ContainsAny(v, " \t\r\n")
}

// validChannel 允许频道 ID 与 #channel-name 两种写法；两者都不含空格。
func validChannel(v string) bool {
	if v == "" || len(v) > 100 {
		return false
	}
	return !strings.ContainsAny(v, " \t\r\n,")
}
