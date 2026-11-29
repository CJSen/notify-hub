package dingtalk

import (
	"errors"
	"strings"
)

// 目标类型（落库值，改动会影响已有数据，勿随意修改）。
const (
	// TargetGroup 群聊：目标是群的 openConversationId（cid...==）。
	// 机器人必须先被装进该群，否则上游返回 invalidParameter.robotCode / 无效会话。
	TargetGroup = "group"
	// TargetUser 单聊：目标是成员的 userId（staffId，企业内唯一）。
	// 钉钉对「主动发起单聊」有开关限制，未发布应用或未开权限时会报
	// chatbotId.notAllow.sendOTO / robot.oto.notExist，属于配置问题而非重试问题。
	TargetUser = "user"
)

// 消息格式（落库值）。
const (
	// MsgMarkdown 用 sampleMarkdown：首屏能看到标题，正文支持加粗、列表、链接。
	MsgMarkdown = "markdown"
	// MsgText 用 sampleText：纯文本，不解释任何 Markdown 语法。
	MsgText = "text"
)

// Config 是钉钉应用机器人的类型化配置视图。
//
// 一个通道 = 一个接收目标；同一应用的凭证可以被多个通道共用，
// token 在 apiClient 里按 AppKey 缓存，不会因为通道多而重复换 token。
type Config struct {
	// AppKey / AppSecret 来自钉钉开发者后台「应用管理 → 凭证与基础信息」。
	// AppSecret 是密钥：不回填明文、更新时留空表示不修改、审计打码。
	AppKey    string
	AppSecret string
	// RobotCode 是机器人编码，缺省等于 AppKey（企业自建应用机器人即如此）。
	// 只有「应用机器人」（在应用后台「消息推送」里单独注册的机器人）才不同。
	RobotCode string
	// TargetType 决定 target_id 怎么解释，也决定前端表单的标签与提示。
	TargetType string
	// TargetID 是接收目标：群聊填 openConversationId，单聊填 userId。
	TargetID string
	// MsgType 是消息格式：markdown / text。
	MsgType string
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
func SecretKeys() []string { return []string{"app_secret"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate 报错，不在这里 panic。
func ParseConfig(m map[string]string) Config {
	return Config{
		AppKey:     strings.TrimSpace(m["app_key"]),
		AppSecret:  strings.TrimSpace(m["app_secret"]),
		RobotCode:  strings.TrimSpace(m["robot_code"]),
		TargetType: TargetTypeOrDefault(m["target_type"]),
		TargetID:   strings.TrimSpace(m["target_id"]),
		MsgType:    MsgTypeOrDefault(m["msg_type"]),
	}
}

// TargetTypeOrDefault 归一化目标类型，非法值回落为单聊。
//
// 缺省走单聊的理由：不是所有人都能把机器人拉进群（需要管理员装应用进群），
// 但扫码创建应用的人自己一定能收到自己的机器人消息；而单聊的 userId
// 又比 openConversationId 容易拿到（通讯录成员详情就有，扫码时也常一并回传）。
// 想发群就显式选群聊，不会被这个默认值挡住。
func TargetTypeOrDefault(v string) string {
	// 大小写不敏感：落库值是小写 group，但 API 调用方手写 "Group" 不该被当成另一种模式。
	if strings.EqualFold(strings.TrimSpace(v), TargetGroup) {
		return TargetGroup
	}
	return TargetUser
}

// MsgTypeOrDefault 归一化消息格式，非法值回落为 Markdown。
func MsgTypeOrDefault(v string) string {
	if strings.TrimSpace(v) == MsgText {
		return MsgText
	}
	return MsgMarkdown
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{
		"target_type": TargetUser,
		"target_id":   "",
		"msg_type":    MsgMarkdown,
		"robot_code":  "",
	}
}

// Robot 返回实际使用的机器人编码：未单独填写时等于 AppKey。
//
// 企业自建应用机器人就是「应用本身」，robotCode 与 AppKey 一致；
// 只有应用后台「消息推送」里另建的机器人（应用机器人）才是独立编码。
func (c Config) Robot() string {
	if c.RobotCode != "" {
		return c.RobotCode
	}
	return c.AppKey
}

// Validate 只做形态校验：凭证是否有效、机器人在不在目标会话里，
// 由 /verify 与一次真实投递决定（上游错误码比本地猜测准确得多）。
func Validate(c Config) error {
	if c.AppKey == "" {
		return errors.New("app_key 不能为空（开发者后台「凭证与基础信息」可查看）")
	}
	if c.AppSecret == "" {
		return errors.New("app_secret 不能为空")
	}
	if c.TargetID == "" {
		if c.TargetType == TargetUser {
			return errors.New("单聊通道需要填 userId（staffId），可在钉钉管理后台「通讯录 → 成员详情」查看")
		}
		return errors.New("群聊通道需要填 openConversationId，可调用「创建企业内部群」接口获取，或从群扩展安装事件里取")
	}
	// 目标 id 的格式由上游判定：openConversationId 会随群类型变化，
	// userId 也可能是手机号形式，本地正则只会误伤合法值。
	if strings.ContainsAny(c.TargetID, " \t\r\n") {
		return errors.New("target_id 中间不能有空白字符")
	}
	return nil
}
