package discord

import (
	"errors"
	"strings"
)

// 通道常量（落库值，改动影响已有数据，勿随意修改）。
const (
	// ChannelType 是 channels.type 的取值。
	ChannelType = "discord_bot"

	// maxChars 是 Discord 单条消息内容上限（2000 字符，按 rune 近似）。
	maxChars = 2000
	// ratePM 是本地令牌桶速率：Discord 对同一频道约 5 条/5 秒（≈60 条/分），
	// 取 0.75 倍留出重试余量。
	ratePM = 45.0
)

// Config 是 Discord 通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	BotToken  string // Bot Token（敏感）
	ChannelID string // 目标频道 ID（雪花 ID，纯数字）；私聊则是 DM 频道 ID
	// DisableMentions 为真时发送 allowed_mentions.parse=[]，
	// 正文里出现 @everyone / @here / @role 不会真的触发提醒。
	DisableMentions bool
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
func SecretKeys() []string { return []string{"bot_token"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate 报错。
func ParseConfig(m map[string]string) Config {
	return Config{
		BotToken:        normalizeToken(m["bot_token"]),
		ChannelID:       strings.TrimSpace(m["channel_id"]),
		DisableMentions: parseBool(m["disable_mentions"], true),
	}
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{"disable_mentions": "true"}
}

// Validate 只做形态校验：真正的可达性由 /bot/check 与一次真实投递决定。
func Validate(c Config) error {
	if c.BotToken == "" {
		return errors.New("缺少必填参数 bot_token")
	}
	if len(c.BotToken) < 30 {
		return errors.New("bot_token 形态不正确（应为 Discord 开发者后台 Bot 页签里 Reset Token 得到的字符串）")
	}
	if c.ChannelID == "" {
		return errors.New("缺少必填参数 channel_id")
	}
	if !validChannelID(c.ChannelID) {
		return errors.New("channel_id 应为纯数字的频道 ID（Discord 里右键频道 →「复制频道 ID」）")
	}
	return nil
}

// normalizeToken 容忍用户把 Authorization 头整段粘进来（"Bot xxx"）。
func normalizeToken(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 4 && strings.EqualFold(v[:4], "bot ") {
		v = strings.TrimSpace(v[4:])
	}
	return v
}

// validChannelID 校验雪花 ID：Discord 的频道 / 私聊 ID 都是纯数字。
// 只做「纯数字 + 长度合理」的判断，不锁死位数，避免未来 ID 长度变化后误拒。
func validChannelID(v string) bool {
	if len(v) < 10 || len(v) > 25 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseBool(v string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
