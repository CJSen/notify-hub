package qq

import "strings"

// 通道类型与目标类型（落库值，改动会影响已有数据，勿随意修改）。
const (
	// ChannelType 是 channels.type 的取值，主 WebUI 与引擎按它匹配发送能力。
	ChannelType = "qq_bot"

	TargetGroup = "group"
	TargetC2C   = "c2c"
)

// Config 是 QQ 通道配置的类型化视图。
// 持久化仍然是通用的 map[string]string（加密后存 channels.config_enc），
// 这里只负责解析与默认值，避免各 handler 里到处写字面量。
type Config struct {
	AppID      string
	AppSecret  string
	TargetType string
	TargetID   string
}

// ParseConfig 从通道配置解析；缺失字段留空，由 Validate 统一报错。
func ParseConfig(m map[string]string) Config {
	c := Config{
		AppID:      strings.TrimSpace(m["app_id"]),
		AppSecret:  strings.TrimSpace(m["app_secret"]),
		TargetType: strings.TrimSpace(m["target_type"]),
		TargetID:   strings.TrimSpace(m["target_id"]),
	}
	if c.TargetType == "" {
		c.TargetType = TargetGroup
	}
	return c
}

// TargetTypeOrDefault 归一化目标类型，非法值回落为 group。
func TargetTypeOrDefault(v string) string {
	switch strings.TrimSpace(v) {
	case TargetC2C:
		return TargetC2C
	case TargetGroup:
		return TargetGroup
	default:
		return TargetGroup
	}
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{"target_type": TargetGroup}
}
