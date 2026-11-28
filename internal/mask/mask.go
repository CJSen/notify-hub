// Package mask 是「哪些通道配置键算密钥」的唯一定义。
//
// 同一份规则被三处语义共用：
//   - 配置接口脱敏回填：密钥只回 has_secret，不回明文；
//   - 更新通道：密钥留空表示「不修改」（BR-11-03）；
//   - 审计与日志：打码成 ***。
//
// 此前 admin 与 store 各自维护一份白名单，已经漂移出两个问题：
// secret 在配置接口被脱敏、却在审计里明文落库；webhook_url 在审计打码、
// 在配置接口又按普通字段处理。规则集中到这里后，新增插件只需命中命名约定，
// 或实现 contract.SecretFieldsProvider 显式声明。
package mask

import "strings"

// builtin 是历史上各平台已经在用的密钥键名，精确匹配。
var builtin = map[string]bool{
	"app_secret": true, "secret": true, "token": true, "bot_token": true,
	"password": true, "api_key": true, "client_secret": true, "app_key": true,
}

// suffixes 兜底新插件的命名习惯（auth_token / signing_key / hook_secret），
// 避免「忘了声明 → 明文回填 + 留空即清空」这类事故。
var suffixes = []string{"_token", "_secret", "_password", "_key", "_apikey", "_passwd"}

// capability 是「本身即凭证」的地址：写接口要能回填，但审计日志必须打码——
// 拿到 webhook 地址就能冒充服务端发消息。
var capability = map[string]bool{"webhook_url": true, "callback_url": true, "hook_url": true}

func normalize(key string) string { return strings.ToLower(strings.TrimSpace(key)) }

// Secret 报告该键是否属于密钥：不回填明文、留空表示不修改。
func Secret(key string) bool {
	k := normalize(key)
	if builtin[k] {
		return true
	}
	for _, s := range suffixes {
		if strings.HasSuffix(k, s) {
			return true
		}
	}
	return false
}

// Capability 报告该键是否为「凭证型地址」：可回填，但审计打码。
func Capability(key string) bool {
	k := normalize(key)
	if capability[k] {
		return true
	}
	return strings.HasSuffix(k, "_webhook")
}

// Redact 返回审计用的脱敏快照。
func Redact(cfg map[string]string) map[string]string { return RedactWith(cfg, nil) }

// RedactWith 在基础规则之外，额外把 extra 里的键也打码
// （插件通过 contract.SecretFieldsProvider 声明的自定义密钥名）。
func RedactWith(cfg map[string]string, extra []string) map[string]string {
	ex := make(map[string]bool, len(extra))
	for _, k := range extra {
		ex[normalize(k)] = true
	}
	out := make(map[string]string, len(cfg))
	for k, v := range cfg {
		if (Secret(k) || Capability(k) || ex[normalize(k)]) && v != "" {
			out[k] = "***"
			continue
		}
		out[k] = v
	}
	return out
}
