package serverchan

import (
	"errors"
	"regexp"
	"strings"
)

const (
	// maxChars 是正文 desp 的 rune 上限，供引擎统一截断使用。
	maxChars = 30000
	// maxDespBytes 是正文 desp 的字节上限：官方说明 desp 约支持 32KB，
	// 留出表单编码与 JSON 外壳余量取 30000 字节。中文按 UTF-8 占 3 字节，
	// 只按 rune 截断会超出平台上限，因此发送前还要做一次字节截断。
	maxDespBytes = 30000
	// ratePM 是本地令牌桶速率：平台限制每分钟最多 50 条，免费版每天 5 条、
	// 会员每天 1000 条（每次 API 请求都计数，失败也计）；
	// 取 20 条/分留足余量，避免短时间触发限流。
	ratePM = 20.0
	// titleMaxRunes 是 title 的平台上限（32 字符）。
	titleMaxRunes = 32
)

// keyVersion 是 SendKey 对应的 Server酱 产品版本。
type keyVersion int

const (
	keyTurbo keyVersion = iota
	keySC3
	keyMax
)

// Config 是 Server酱通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	// SendKey 是 SendKey（敏感，命中 *_key 规则）：
	// Server酱³ 以 sctp 开头（sctp{uid}t...），Turbo 以 SCT 开头，
	// Server酱 Max 以 scx- 开头（scx-{uid}-{token}，区分大小写）。
	SendKey string
	// Short 是消息卡片摘要（short），各版本通用，可选。
	Short string
	// Tags 是标签列表，仅 Server酱³ 与 Server酱 Max 生效，多个用 | 分隔。
	Tags string
	// Channel 是推送通道，仅 Server酱 Turbo 生效，多个用 | 分隔。
	Channel string
	// OpenID 是抄送的 openid，仅 Server酱 Turbo 生效（企业微信应用消息与测试号通道）。
	OpenID string
	// NoIP 为 "1" 表示隐藏调用 IP（noip=1），仅 Server酱 Turbo 生效。
	NoIP string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
func SecretKeys() []string { return []string{"send_key"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate。
func ParseConfig(m map[string]string) Config {
	return Config{
		SendKey: strings.TrimSpace(m["send_key"]),
		Short:   strings.TrimSpace(m["short"]),
		Tags:    strings.TrimSpace(m["tags"]),
		Channel: strings.TrimSpace(m["channel"]),
		OpenID:  strings.TrimSpace(m["openid"]),
		NoIP:    normalizeNoIP(m["noip"]),
	}
}

// normalizeNoIP 把开关值归一化为 "1" 或 ""。
func normalizeNoIP(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return "1"
	default:
		return ""
	}
}

// Defaults 是本 Provider 的配置默认值：没有必须预置的默认项。
func Defaults() map[string]string { return map[string]string{} }

var (
	// sc3KeyRe 匹配 Server酱³ 的 SendKey：sctp{uid}t{secret}。
	sc3KeyRe = regexp.MustCompile(`(?i)^sctp(\d+)t[^\s/?#]+$`)
	// maxKeyRe 匹配 Server酱 Max 的 SendKey：scx-{uid}-{token}（uid 为正整数且无前导 0，
	// Key 区分大小写，与官方 serverchan-sdk 一致）。
	maxKeyRe = regexp.MustCompile(`^scx-([1-9][0-9]{0,19})-([^\s/?#]+)$`)
)

// detectKey 识别 SendKey 版本：sc3 为 Server酱³，max 为 Server酱 Max，
// turbo 为 Server酱 Turbo；uid 仅在 Server酱³ / Max 时非空。
func detectKey(key string) (ver keyVersion, uid string, ok bool) {
	if m := sc3KeyRe.FindStringSubmatch(key); m != nil {
		return keySC3, m[1], true
	}
	if m := maxKeyRe.FindStringSubmatch(key); m != nil {
		return keyMax, m[1], true
	}
	if strings.HasPrefix(strings.ToUpper(key), "SCT") {
		if len(key) >= 8 && !strings.ContainsAny(key, " \t\r\n/?#") {
			return keyTurbo, "", true
		}
	}
	return keyTurbo, "", false
}

// Validate 只做形态校验：SendKey 是否有效由一次真实投递决定。
func Validate(c Config) error {
	if c.SendKey == "" {
		return errors.New("缺少必填参数 send_key（Server酱的 SendKey）")
	}
	if _, _, ok := detectKey(c.SendKey); !ok {
		return errors.New("send_key 形态不正确：Server酱³ 为 sctp 开头（如 sctp12345t...），Server酱 Max 为 scx- 开头（如 scx-12345-...），Server酱 Turbo 为 SCT 开头（如 SCT12345T...）")
	}
	return nil
}

// endpointFor 按 SendKey 前缀返回发送接口：
//   - Server酱³:   https://{uid}.push.ft07.com/send/{key}.send
//   - Server酱 Max: https://{uid}.max.ft07.com/{key}.send
//   - Turbo:       https://sctapi.ftqq.com/{key}.send
func endpointFor(key string) (string, bool) {
	ver, uid, ok := detectKey(key)
	if !ok {
		return "", false
	}
	switch ver {
	case keySC3:
		return "https://" + uid + ".push.ft07.com/send/" + key + ".send", true
	case keyMax:
		return "https://" + uid + ".max.ft07.com/" + key + ".send", true
	default:
		return "https://sctapi.ftqq.com/" + key + ".send", true
	}
}
