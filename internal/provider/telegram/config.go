package telegram

import (
	"fmt"
	"strconv"
	"strings"
)

// 通道常量（落库值，改动影响已有数据，勿随意修改）。
const (
	// ChannelType 是 channels.type 的取值。
	ChannelType = "telegram_bot"

	// maxChars 是 Bot API 单条消息上限（UTF-16 长度，这里按 rune 近似，偏保守）。
	maxChars = 4096
	// ratePM 是本地令牌桶速率：Telegram 对同一会话约 20 条/分，取 0.9 倍。
	ratePM = 18.0
)

// Config 是 Telegram 通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	BotToken       string // 123456789:AA...（敏感）
	ChatID         string // 会话 id：群/频道为负数，或 @channelusername
	ThreadID       int    // 论坛话题的 message_thread_id，0 表示不指定
	DisablePreview bool   // 关闭链接预览
}

// ParseConfig 解析通道配置；非法 thread_id 归零，其余缺失字段留空交给 Validate。
func ParseConfig(m map[string]string) Config {
	c := Config{
		BotToken: strings.TrimSpace(m["bot_token"]),
		ChatID:   strings.TrimSpace(m["chat_id"]),
	}
	if v, err := strconv.Atoi(strings.TrimSpace(m["thread_id"])); err == nil && v > 0 {
		c.ThreadID = v
	}
	c.DisablePreview = parseBool(m["disable_preview"])
	return c
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{"disable_preview": "true"}
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// validChatID 允许数字 id（群/频道为负）或 @channelusername。
func validChatID(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	if strings.HasPrefix(v, "@") {
		return len(v) > 1
	}
	_, err := strconv.ParseInt(v, 10, 64)
	return err == nil
}

// validBotToken 只做形态校验：<digits>:<rest>，真正的有效性由 getMe 决定。
func validBotToken(v string) bool {
	v = strings.TrimSpace(v)
	head, tail, ok := strings.Cut(v, ":")
	if !ok || len(tail) < 20 {
		return false
	}
	if _, err := strconv.ParseInt(head, 10, 64); err != nil {
		return false
	}
	return true
}

func validateConfig(c Config) error {
	if c.BotToken == "" {
		return fmt.Errorf("缺少必填参数 bot_token")
	}
	if !validBotToken(c.BotToken) {
		return fmt.Errorf("bot_token 形态不正确（应形如 123456789:AA...）")
	}
	if c.ChatID == "" {
		return fmt.Errorf("缺少必填参数 chat_id")
	}
	if !validChatID(c.ChatID) {
		return fmt.Errorf("chat_id 需为数字（群/频道为负数）或 @channelusername")
	}
	return nil
}
