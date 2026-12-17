package bark

import (
	"errors"
	"net/url"
	"strings"
)

const (
	// defaultServerURL 是 Bark 官方推送服务地址；自建 bark-server 可填到 server_url。
	defaultServerURL = "https://api.day.app"

	// maxChars 是正文的实用长度上限：Bark 走 APNs，整包载荷上限 4KB；
	// 按 UTF-8 最坏 3 字节/字符并给 JSON 外壳留余量，取 1000 字符（rune）。
	maxChars = 1000
	// ratePM 是本地令牌桶速率：官方没有明确频控（异常错误过多会临时封 IP），
	// 按 1 条/秒/设备 取 60 条/分留足余量；自建服务不受此限。
	ratePM = 60.0
)

// Config 是 Bark 通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	// ServerURL 是 Bark 服务根地址（官方默认 https://api.day.app，自建填自己的域名）。
	ServerURL string
	// DeviceKey 是 Bark App 推送地址里的设备 Key（敏感，命中 *_key 规则）。
	DeviceKey string
	// Group 是通知分组名，同组通知在通知中心折叠。
	Group string
	// Sound 是通知铃声名，留空用 Bark 默认。
	Sound string
	// Level 是通知级别：active / timeSensitive / passive / critical。
	Level string
	// URL 是默认点击跳转地址；消息自带 link 时优先用消息里的。
	URL string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
func SecretKeys() []string { return []string{"device_key"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate。
func ParseConfig(m map[string]string) Config {
	c := Config{
		ServerURL: strings.TrimSpace(m["server_url"]),
		DeviceKey: strings.TrimSpace(m["device_key"]),
		Group:     strings.TrimSpace(m["group"]),
		Sound:     strings.TrimSpace(m["sound"]),
		Level:     normalizeLevel(m["level"]),
		URL:       strings.TrimSpace(m["url"]),
	}
	if c.ServerURL == "" {
		c.ServerURL = defaultServerURL
	}
	return c
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{
		"server_url": defaultServerURL,
		"level":      "active",
	}
}

// normalizeLevel 归一化通知级别；非法值原样保留，由 Validate 给出错误。
func normalizeLevel(v string) string {
	s := strings.TrimSpace(v)
	switch strings.ToLower(s) {
	case "":
		return "active"
	case "active":
		return "active"
	case "timesensitive":
		return "timeSensitive"
	case "passive":
		return "passive"
	case "critical":
		return "critical"
	default:
		return s
	}
}

// Validate 只做形态校验：真正的可达性与 Key 有效性由一次真实投递决定。
func Validate(c Config) error {
	if c.DeviceKey == "" {
		return errors.New("缺少必填参数 device_key（Bark App 推送地址里的 Key）")
	}
	lowerKey := strings.ToLower(c.DeviceKey)
	if strings.HasPrefix(lowerKey, "http://") || strings.HasPrefix(lowerKey, "https://") {
		return errors.New("device_key 填成了完整地址：这里只填推送地址最后一段的 Key，自建服务地址请填到 server_url")
	}
	if len(c.DeviceKey) > 128 || strings.ContainsAny(c.DeviceKey, " \t\r\n/?#") {
		return errors.New("device_key 形态不正确（应为 Bark App 推送地址里的 Key，不含空格、斜杠或 ?）")
	}
	if err := validateServerURL(c.ServerURL); err != nil {
		return err
	}
	switch c.Level {
	case "active", "timeSensitive", "passive", "critical":
	default:
		return errors.New("level 只能是 active、timeSensitive、passive 或 critical")
	}
	if c.URL != "" {
		u := strings.ToLower(c.URL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return errors.New("url 必须以 http:// 或 https:// 开头（可留空）")
		}
	}
	return nil
}

func validateServerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("server_url 形态不正确（如 https://api.day.app）")
	}
	if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
		return errors.New("server_url 必须以 http:// 或 https:// 开头")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("server_url 不应带查询参数或片段")
	}
	return nil
}

// pushEndpoint 返回推送接口地址：既接受服务根地址，也接受已经带 /push 的完整地址。
func pushEndpoint(server string) string {
	s := strings.TrimRight(strings.TrimSpace(server), "/")
	if strings.HasSuffix(strings.ToLower(s), "/push") {
		return s
	}
	return s + "/push"
}
