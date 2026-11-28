package provider_demo

import (
	"errors"
	"strings"
)

// Config 是示例通道的类型化配置视图。
//
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc），
// 这里只做「解析 → 校验 → 使用」的类型化中间层：新增插件时复制这个文件，
// 把字段换成自己平台需要的（bot_token / chat_id / webhook_url ...），
// Sender 里只跟 Config 打交道，不再到处 cfg["xxx"]。
type Config struct {
	// URL 是消息投递地址。属于凭证型地址：审计日志会打码。
	URL string
	// AuthToken 是可选的上游鉴权令牌，非空时以 Authorization: Bearer 发送。
	// 键名 auth_token 命中 internal/mask 的后缀规则（*_token），
	// 因此自动获得「不回填明文 + 留空表示不修改 + 审计打码」三件事；
	// 命名不在规则内时才需要实现 contract.SecretFieldsProvider。
	AuthToken string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
// 字段名已命中内置规则，这里仍显式声明一次：既是示例，也让改名后忘记同步时留下痕迹。
func SecretKeys() []string { return []string{"auth_token"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate 报错，不在这里 panic。
func ParseConfig(m map[string]string) Config {
	return Config{
		URL:       strings.TrimSpace(m["webhook_url"]),
		AuthToken: strings.TrimSpace(m["auth_token"]),
	}
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
// 主程序通过 contract.ConfigDefaulter 读取，创建通道时自动套用。
func Defaults() map[string]string {
	return map[string]string{"webhook_url": ""}
}

// Validate 只做形态校验：真正的可达性由 /probe 与一次真实投递决定。
func Validate(c Config) error {
	if c.URL == "" {
		return errors.New("webhook_url 不能为空")
	}
	if !strings.HasPrefix(c.URL, "http://") && !strings.HasPrefix(c.URL, "https://") {
		return errors.New("webhook_url 必须以 http:// 或 https:// 开头")
	}
	return nil
}
