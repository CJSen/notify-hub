package feishu_bot

import (
	"errors"
	"strings"
)

// 目标类型（落库值，改动会影响已有数据，勿随意修改）。
const (
	// TargetP2P 单聊：消息落到「用户 × 机器人」的私聊。
	// 目标可能是 open_id（ou_ 开头）或邮箱；扫码创建应用时飞书会直接返回
	// 扫码人自己的 open_id，所以这是零配置的默认形态。
	TargetP2P = "p2p"
	// TargetGroup 群聊：目标是群 chat_id（oc_ 开头）。
	// 群聊靠「选择群」从 im/v1/chats 列出的群里挑；单聊靠「选择接收人」从
	// contact/v3/scopes 给出的可发范围里挑——两个接口互补，一个列群一个列人。
	TargetGroup = "group"
)

// Config 是飞书应用机器人的类型化配置视图。
//
// 与「自定义机器人」的区别：这里不再有一个自带 token 的 Webhook URL，
// 而是应用级凭证（App ID / App Secret）+ 会话级目标（target_id）。
// 一个通道 = 一个接收目标，凭证可以多个通道共用。
type Config struct {
	// AppID / AppSecret 来自飞书开发者后台「凭证与基础信息」，
	// 也可以用「扫码创建应用」一次性拿到。
	// AppSecret 是密钥：不回填明文、更新时留空表示不修改、审计打码。
	AppID     string
	AppSecret string
	// TargetType 决定 target_id 怎么解释，也决定前端该走扫码建应用还是选群。
	TargetType string
	// TargetID 是接收目标：群聊 oc_xxx；单聊 ou_xxx 或邮箱地址。
	// 三种形态都能推出 receive_id_type，所以不再单独存一个类型字段。
	TargetID string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
func SecretKeys() []string { return []string{"app_secret"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate 报错，不在这里 panic。
//
// 兼容 0.2.x 的 chat_id / open_id / email 三个字段：老通道升级后没有
// target_id，此时按「chat_id 优先、其次 open_id、最后 email」回退，
// 并据来源修正 target_type，避免默认值把群聊误判成单聊。
func ParseConfig(m map[string]string) Config {
	c := Config{
		AppID:      strings.TrimSpace(m["app_id"]),
		AppSecret:  strings.TrimSpace(m["app_secret"]),
		TargetType: TargetTypeOrDefault(m["target_type"]),
		TargetID:   strings.TrimSpace(m["target_id"]),
	}
	if c.TargetID == "" {
		switch {
		case strings.TrimSpace(m["chat_id"]) != "":
			c.TargetType, c.TargetID = TargetGroup, strings.TrimSpace(m["chat_id"])
		case strings.TrimSpace(m["open_id"]) != "":
			c.TargetType, c.TargetID = TargetP2P, strings.TrimSpace(m["open_id"])
		case strings.TrimSpace(m["email"]) != "":
			c.TargetType, c.TargetID = TargetP2P, strings.TrimSpace(m["email"])
		}
	}
	return c
}

// TargetTypeOrDefault 归一化目标类型，非法值回落为单聊。
func TargetTypeOrDefault(v string) string {
	if strings.TrimSpace(v) == TargetGroup {
		return TargetGroup
	}
	return TargetP2P
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
//
// 默认单聊：通知场景命中一个人最直接，且不需要第三方配合建群；
// 想发群里就要显式改一次，用户自己清楚在干什么。
func Defaults() map[string]string {
	return map[string]string{"target_type": TargetP2P, "target_id": ""}
}

// Validate 只做形态校验：凭证是否有效、机器人是否在目标会话里，
// 由 /verify 与一次真实投递决定。
func Validate(c Config) error {
	if c.AppID == "" {
		return errors.New("app_id 不能为空")
	}
	// 飞书自建应用的 App ID 一律以 cli_ 开头；不符基本是把 App Secret 填错了位置。
	if !strings.HasPrefix(c.AppID, "cli_") {
		return errors.New("app_id 应以 cli_ 开头（在开发者后台「凭证与基础信息」获取）")
	}
	if c.AppSecret == "" {
		return errors.New("app_secret 不能为空")
	}
	if c.TargetID == "" {
		if c.TargetType == TargetGroup {
			return errors.New("群聊通道需要填 chat_id，可点「选择群」从机器人所在的群里挑")
		}
		return errors.New("单聊通道需要填 open_id 或邮箱，可点「选择接收人」从可发范围里挑")
	}
	if c.TargetType == TargetGroup {
		if !strings.HasPrefix(c.TargetID, "oc_") {
			return errors.New("群聊的 chat_id 应以 oc_ 开头，可点「选择群」从机器人所在的群里挑")
		}
		return nil
	}
	// 单聊：邮箱按 @ 判定，其余必须是 open_id。
	if strings.Contains(c.TargetID, "@") {
		return nil
	}
	if !strings.HasPrefix(c.TargetID, "ou_") {
		return errors.New("单聊目标应是 ou_ 开头的 open_id 或邮箱，可点「选择接收人」从可发范围里挑")
	}
	return nil
}

// Receiver 返回发送目标与 receive_id_type。
//
// receive_id_type 由 target_id 的形态推出而不是由 target_type 决定：
// 单聊既可能填 open_id 也可能填邮箱，多存一个字段只会多一处不一致。
func Receiver(c Config) (id, idType string) {
	if c.TargetID == "" {
		return "", ""
	}
	if c.TargetType == TargetGroup {
		return c.TargetID, "chat_id"
	}
	if strings.Contains(c.TargetID, "@") {
		return c.TargetID, "email"
	}
	return c.TargetID, "open_id"
}
