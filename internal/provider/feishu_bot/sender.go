package feishu_bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// apiTimeout 单次上游调用的默认上限（Env.HTTP 未注入时使用）。
	apiTimeout = 15 * time.Second
	// maxChars 飞书 text 消息的实用上限：官方上限远大于此，
	// 但一段通知超过 4000 字已不适合在会话里读，超出交给 Truncate。
	maxChars = 4000
	// ratePM 飞书发消息接口的租户级频控远高于此，这里按「不打扰人」定，
	// 单群 100 条/分已是通知场景的上限。
	ratePM = 100
)

// Sender 实现 adapter.Sender：以飞书应用身份向 chat_id 或邮箱投递文本。
type Sender struct {
	env         *contract.Env
	channelType string
	api         *apiClient
}

// newSender 的通道类型来自 meta.json（缺省等于插件名）。
// api 与 Env.HTTP 共享连接池，token 缓存在 api 内、按 AppID 复用。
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
	id, _ := Receiver(c)
	return c.AppID + "/" + id
}

func (s *Sender) Validate(cfg map[string]string) error {
	return Validate(ParseConfig(cfg))
}

// Send 换 token 后调用 im/v1/messages。
//
// token 有效期 2 小时，缓存里提前 5 分钟刷新；万一仍撞上失效（多实例、
// 服务端提前作废），识别 code=99991663 后强制丢弃缓存重试一次。
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	res := adapter.Result{}
	c := ParseConfig(cfg)
	if err := Validate(c); err != nil {
		return res, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}

	text, truncated := adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
	res.Truncated = truncated

	receiveID, receiveIDType := Receiver(c)
	// 去重键只取决于「哪条消息发往哪个目标」，重试与恢复会自然得到同一个值。
	idem := idemKey(msg.ID, receiveID)

	msgID, err := s.deliver(ctx, c, receiveID, receiveIDType, text, idem)
	if ae := asAPIError(err); ae != nil && ae.Code == codeTokenInvalid {
		s.api.invalidate(c.AppID)
		msgID, err = s.deliver(ctx, c, receiveID, receiveIDType, text, idem)
	}
	if err != nil {
		return res, classify(err)
	}
	res.PlatformMsgID = msgID
	return res, nil
}

// idemKey 派生飞书请求体的 uuid（1 小时内相同 uuid 至多成功一条）。
//
// 消息 ID 为空表示调用方直接构造的 Message（通道自测、单测），此时不去重：
// 重复发同一条测试消息本就是管理员想要的。
func idemKey(messageID, receiveID string) string {
	if messageID == "" {
		return ""
	}
	// uuid 上限 50 字符，取 sha256 前 16 字节的十六进制（32 字符）。
	sum := sha256.Sum256([]byte(messageID + "|" + receiveID))
	return hex.EncodeToString(sum[:16])
}

func (s *Sender) deliver(ctx context.Context, c Config, receiveID, receiveIDType, text, idem string) (string, error) {
	token, err := s.api.TenantToken(ctx, c.AppID, c.AppSecret)
	if err != nil {
		return "", err
	}
	return s.api.SendText(ctx, token, receiveID, receiveIDType, text, idem)
}

// classify 把上游错误翻译成引擎认识的四档，决定是否重试。
func classify(err error) error {
	if err == nil {
		return nil
	}
	ae := asAPIError(err)
	if ae == nil {
		// 连网、超时、DNS：都可重试。
		return adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
	}
	code := strconv.Itoa(ae.Code)
	switch {
	case ae.Code == codeRateLimited || ae.HTTPStatus == 429 || ae.HTTPStatus >= 500:
		return adapter.NewError(adapter.ErrRetryable, ae.HTTPStatus, code, ae.Msg)
	case ae.Code == codeTokenInvalid, ae.Code == codeNoPermission,
		ae.Code == codeBotNotInChat, ae.Code == codeBotDisabled:
		// 凭证错、缺权限、机器人不在会话、未开机器人能力：重试无用，改配置。
		return adapter.NewError(adapter.ErrConfig, ae.HTTPStatus, code, ae.Msg)
	default:
		return adapter.NewError(adapter.ErrInvalid, ae.HTTPStatus, code, ae.Msg)
	}
}
