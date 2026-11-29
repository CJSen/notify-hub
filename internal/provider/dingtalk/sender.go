package dingtalk

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// apiTimeout 单次上游调用的默认上限（Env.HTTP 未注入时使用）。
	apiTimeout = 15 * time.Second
	// maxChars 是保守上限：msgParam 官方限制 15000 字节，
	// 而正文会被 JSON 序列化一次（每字节约膨胀 1/8），中文按 3 字节算，
	// 3500 字的上限在序列化后仍有余量。
	maxChars = 3500
	// ratePM 钉钉机器人侧的通告频控约 20 条/分，本地令牌桶不超过它。
	ratePM = 20
)

// Sender 实现 adapter.Sender：以企业内部应用机器人身份投递文本 / Markdown。
type Sender struct {
	env         *contract.Env
	channelType string
	api         *apiClient
}

// newSender 的通道类型来自 meta.json（缺省等于插件名）。
// api 与 Env.HTTP 共享连接池，token 缓存在 api 内、按 AppKey 复用。
func newSender(env *contract.Env, channelType string) *Sender {
	var hc *http.Client
	if env != nil {
		hc = env.HTTP
	}
	return &Sender{env: env, channelType: channelType, api: newAPIClient(hc)}
}

func (s *Sender) Type() string       { return s.channelType }
func (s *Sender) MaxChars() int      { return maxChars }
func (s *Sender) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按应用+目标分桶：同一会话共用一个令牌桶。
func (s *Sender) RateKey(cfg map[string]string) string {
	c := ParseConfig(cfg)
	return c.AppKey + "/" + c.TargetID
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// Send 换 token 后调用 groupMessages/send 或 oToMessages/batchSend。
//
// 钉钉这两个接口没有幂等键，重复投递会真的发出两条，所以这里不做重试，
// 是否重试交给引擎按错误分类决定（见 classify）。
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	text, truncated := adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
	res.Truncated = truncated

	msgKey, msgParam, err := payload(c, msg, text)
	if err != nil {
		return res, adapter.NewError(adapter.ErrInvalid, 0, "", err.Error())
	}

	id, err := s.deliver(ctx, c, msgKey, msgParam)
	// token 可能被提前作废（多实例轮换密钥、服务端清理）：清掉缓存重试一次。
	if isTokenInvalid(err) {
		s.api.invalidate(c.AppKey)
		id, err = s.deliver(ctx, c, msgKey, msgParam)
	}
	if err != nil {
		return res, classify(err)
	}
	res.PlatformMsgID = id
	return res, nil
}

func (s *Sender) deliver(ctx context.Context, c Config, msgKey, msgParam string) (string, error) {
	token, err := s.api.AccessToken(ctx, c.AppKey, c.AppSecret)
	if err != nil {
		return "", err
	}
	if c.TargetType == TargetUser {
		r, err := s.api.SendUser(ctx, token, c.Robot(), c.TargetID, msgKey, msgParam)
		if err != nil {
			return "", err
		}
		// 批量接口用「无效/被限流名单」表达失败，HTTP 仍是 200，必须显式判空。
		switch {
		case len(r.InvalidStaffIDList) > 0:
			return "", &apiError{
				Code: "staffId.notExisted", HTTPStatus: http.StatusBadRequest,
				Msg: "userId 不存在或不在应用可见范围内：" + c.TargetID,
			}
		case len(r.FlowControlledStaffIDList) > 0:
			return "", &apiError{
				Code: "send.too.fast", HTTPStatus: http.StatusTooManyRequests,
				Msg: "该成员被限流，稍后重试",
			}
		}
		return r.ProcessQueryKey, nil
	}
	return s.api.SendGroup(ctx, token, c.Robot(), c.TargetID, msgKey, msgParam)
}

// payload 组装 msgKey 与 msgParam。
//
// markdown 的 title 是必填项（会话列表里透出的那一行），调用方没给标题时
// 取正文首行，避免被上游以 miss.param.markdownTotitle 拒绝。
func payload(c Config, msg adapter.Message, text string) (string, string, error) {
	if c.MsgType == MsgText {
		raw, err := json.Marshal(map[string]string{"content": text})
		return "sampleText", string(raw), err
	}
	title := strings.TrimSpace(msg.Title)
	if title == "" {
		title = defaultTitle(text)
	}
	raw, err := json.Marshal(map[string]string{"title": title, "text": linkAsMarkdown(text, msg.Link)})
	return "sampleMarkdown", string(raw), err
}

// linkAsMarkdown 把正文末尾的裸链接换成 Markdown 链接。
// 钉钉的 markdown 渲染对裸 URL 不保证可点，换成 [查看详情](url) 才能点。
// 正文被 Truncate 截断时链接可能已不完整，此时原样返回，不改动内容。
func linkAsMarkdown(text, link string) string {
	if link == "" {
		return text
	}
	tail := "\n\n" + link
	if !strings.Contains(text, tail) {
		return text
	}
	return strings.Replace(text, tail, "\n\n[查看详情]("+link+")", 1)
}

func defaultTitle(text string) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	r := []rune(line)
	if len(r) > 20 {
		line = string(r[:20]) + "…"
	}
	if line == "" {
		return "notify-hub 通知"
	}
	return line
}

// classify 把上游错误翻译成引擎认识的四档，决定是否重试。
//
// 钉钉的限流（send.too.fast / too.many.group）与「消息类型不支持」都以
// HTTP 400 返回，只看状态码会把「该退避重试的」判成永久失败，所以必须解 code。
func classify(err error) error {
	if err == nil {
		return nil
	}
	ae := asAPIError(err)
	if ae == nil {
		// 连网、超时、DNS：都可重试。
		return adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
	}
	code := strings.ToLower(ae.Code)
	switch {
	case ae.HTTPStatus >= 500, ae.HTTPStatus == http.StatusTooManyRequests,
		containsAny(code, retryCodes):
		return adapter.NewError(adapter.ErrRetryable, ae.HTTPStatus, ae.Code, ae.Msg)
	case isTokenInvalid(err):
		return adapter.NewError(adapter.ErrConfig, ae.HTTPStatus, ae.Code,
			ae.Msg+"（AppKey / AppSecret 不正确，或 accessToken 已被作废）")
	case containsAny(code, configCodes):
		return adapter.NewError(adapter.ErrConfig, ae.HTTPStatus, ae.Code, ae.Msg)
	case containsAny(code, contentCodes):
		return adapter.NewError(adapter.ErrContent, ae.HTTPStatus, ae.Code, ae.Msg)
	default:
		// 含 invalid.openConversationId / staffId.notExisted / group.disbanded：
		// 目标不存在或已失效，重试无用。
		return adapter.NewError(adapter.ErrInvalid, ae.HTTPStatus, ae.Code, ae.Msg)
	}
}

// retryCodes 是可退避重试的上游错误片段（限流与系统抖动）。
var retryCodes = []string{
	"send.too.fast",       // 触发频控
	"too.many.group",      // 群发送限流
	"too.many.people",     // 人发送限流
	"flowcontrol",         // 单聊接口返回的 flowControlledStaffIdList
	"system.error",        // 未知系统错误
	"send.ding.exception", // DING 消息异常
	"unknown.send.result", // 结果未知：上游可能已送达，交由引擎的退避策略决定
}

// configCodes 是需要改配置/开权限的错误片段，重试无用。
var configCodes = []string{
	"invalidclientidorsecret", // AppKey / AppSecret 错
	"missingappkey", "missingappsecret",
	"send.forbidden",             // 被禁止发送
	"bot.forbidden.sendmessage",  // 账户被禁言
	"chatbotid.notallow.sendoto", // 不允许主动发单聊
	"robot.oto.notexist",         // 没有有效的单聊会话
	"robotcode.auth",             // AppKey 与机器人不匹配
	"robotcode.invalid", "robotcode.notexsit", "robotcode.empty", "robotcode.missing",
	"bot.stopped",                              // 机器人已停用
	"template.not.existed", "template.stopped", // 消息模板不可用
	"ip.not.match", "keywords.not.match", "sign.not.match",
	"auth.error", "unauthorized", "resource.unavailable",
	"conversation.org.notmatch", // token 无权操作该会话
	"resource.not.found",
}

// contentCodes 是内容被拒的错误片段。
var contentCodes = []string{
	"msgparam.toolong", // 内容超长
	"msg.unsupport",    // 不支持的消息类型
	"contain.notallowed",
	"contain.unsafe.url",
	"miss.param", // 缺必填字段（title/text/content）
}

// isTokenInvalid 判断是否为「token 失效」这一类错误，用于清缓存重试一次。
func isTokenInvalid(err error) bool {
	ae := asAPIError(err)
	if ae == nil {
		return false
	}
	if ae.HTTPStatus == http.StatusUnauthorized {
		return true
	}
	code := strings.ToLower(ae.Code)
	// AuthenticationFailed.MissingParameter 表示缺 token 头，同样是本地凭证问题。
	if strings.Contains(code, "invalidauthentication") || strings.Contains(code, "authenticationfailed") {
		return true
	}
	if !strings.Contains(code, "token") {
		return false
	}
	return containsAny(code, []string{"invalid", "notexist", "expired", "illegal"})
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
