// Package qq 提供 QQ 官方机器人的全部接入能力，是 notify-hub 的一个 provider：
//   - 主动消息投递（qq.go，实现 adapter.Sender，注册为 qq_bot）
//   - 扫码创建 / 绑定机器人（bind.go，调 q.qq.com 非公开接口）
//   - 临时 WebSocket 抓取 openid（discover.go，供 WebUI 引导配置）
//   - botgo 的进程级日志设置（sdklog.go）
//
// 本包只依赖 adapter 契约，不反向依赖 engine / admin。
package qq

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tencent-connect/botgo"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/errs"
	"github.com/tencent-connect/botgo/openapi"
	"github.com/tencent-connect/botgo/token"
	"golang.org/x/oauth2"

	"notifyhub/internal/adapter"
)

const (
	maxChars = 1000 // 官方未公开明确上限，按客户端展示效果取值（PRD 8.1）
	ratePM   = 16.0 // 平台 20 条/分/目标 × 0.8
	// apiTimeout 是单次 HTTP 调用上限；通道级超时由 ctx 控制，取两者的最小值。
	apiTimeout = 15 * time.Second
)

// QQ 实现 QQ 官方机器人（群 / 单聊）主动消息投递。
// access_token 由 botgo 的 token source 托管（内部 singleflight + 提前刷新），
// 这里按 app_id 复用 tokenSource 与 OpenAPI 实例，避免每条消息重取 token、重建连接池。
type QQ struct {
	mu          sync.Mutex
	apis        map[string]*apiEntry
	channelType string
}

// apiEntry 一个 app_id 对应一套 tokenSource + OpenAPI；secret 轮换时整条重建。
type apiEntry struct {
	secretHash [32]byte
	ts         oauth2.TokenSource
	api        openapi.OpenAPI
}

// NewSender 创建发送适配器。botgo 的 HTTP 客户端由 SDK 自持，不接受外部注入。
func NewSender() *QQ { return newSender(ChannelType) }

// newSender 的通道类型来自 meta.json（缺省等于插件名），改名不必再改常量。
func newSender(channelType string) *QQ {
	if channelType == "" {
		channelType = ChannelType
	}
	return &QQ{apis: map[string]*apiEntry{}, channelType: channelType}
}

// api 取（必要时创建）该 app_id 的 OpenAPI 实例：secret 不变则复用，变了重建并覆盖。
func (q *QQ) api(appID, secret string) openapi.OpenAPI {
	hash := sha256.Sum256([]byte(secret))

	q.mu.Lock()
	defer q.mu.Unlock()
	if e, ok := q.apis[appID]; ok && e.secretHash == hash {
		return e.api
	}
	ts := token.NewQQBotTokenSource(&token.QQBotCredentials{AppID: appID, AppSecret: secret})
	api := botgo.NewOpenAPI(appID, ts).WithTimeout(apiTimeout)
	q.apis[appID] = &apiEntry{secretHash: hash, ts: ts, api: api}
	return api
}

func (q *QQ) Type() string       { return q.channelType }
func (q *QQ) MaxChars() int      { return maxChars }
func (q *QQ) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按 target_id 分桶：QQ 的 20 条/分是按单群/单好友计（PRD 8.1）。
func (q *QQ) RateKey(cfg map[string]string) string {
	return strings.TrimSpace(cfg["target_id"])
}

func (q *QQ) Validate(cfg map[string]string) error {
	for _, k := range []string{"app_id", "app_secret", "target_id"} {
		if strings.TrimSpace(cfg[k]) == "" {
			return fmt.Errorf("缺少必填参数 %s", k)
		}
	}
	switch strings.TrimSpace(cfg["target_type"]) {
	case "group", "c2c":
	default:
		return fmt.Errorf("target_type 必须是 group 或 c2c")
	}
	return nil
}

func (q *QQ) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	text, truncated := render(msg)
	res := adapter.Result{Truncated: truncated}

	appID := strings.TrimSpace(cfg["app_id"])
	targetID := strings.TrimSpace(cfg["target_id"])

	api := q.api(appID, cfg["app_secret"])

	// botgo 只在 error 里透出状态码 + body，Retry-After 头需要靠响应过滤器捞回来。
	ra := &retryAfter{}
	callCtx := context.WithValue(ctx, retryAfterKey{}, ra)

	body := &dto.MessageToCreate{Content: text, MsgType: dto.TextMsg}
	var sent *dto.Message
	var err error
	if strings.TrimSpace(cfg["target_type"]) == "group" {
		sent, err = api.PostGroupMessage(callCtx, targetID, body)
	} else {
		sent, err = api.PostC2CMessage(callCtx, targetID, body)
	}
	if err != nil {
		return res, wrapError(err, ra.duration(), ctx.Err())
	}
	if sent != nil {
		res.PlatformMsgID = sent.ID
	}
	return res, nil
}

// render 组装并截断文本（纯函数，便于单测）。
func render(msg adapter.Message) (string, bool) {
	return adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
}

// wrapError 把 botgo 的 error 归一成 adapter.Error：*errs.Err 携带 HTTP 状态码与原始 body。
func wrapError(err error, headerRetryAfter time.Duration, ctxErr error) *adapter.Error {
	var be *errs.Err
	if errors.As(err, &be) {
		ae := parseAPIError(be.Code(), []byte(be.Text()))
		if ae.RetryAfter == 0 && headerRetryAfter > 0 {
			ae.RetryAfter = headerRetryAfter
		}
		return ae
	}
	if ctxErr != nil {
		return adapter.NewError(adapter.ErrRetryable, 0, "", "请求超时: "+ctxErr.Error())
	}
	// token source 在凭据错误时返回 "<code>.<message>" 形式的业务错误（见 botgo token 实现）。
	if code, ok := tokenErrCode(err.Error()); ok {
		return adapter.NewError(adapter.ErrConfig, 0, code, err.Error())
	}
	return adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
}

// parseAPIError 解析平台错误体（{code,message,err_code,trace_id,retry_after}）。
func parseAPIError(status int, raw []byte) *adapter.Error {
	var e struct {
		Code       json.RawMessage `json:"code"`
		Message    string          `json:"message"`
		ErrCode    int             `json:"err_code"`
		TraceID    string          `json:"trace_id"`
		RetryAfter json.RawMessage `json:"retry_after"`
	}
	_ = json.Unmarshal(raw, &e)

	codeStr := strings.Trim(strings.TrimSpace(string(e.Code)), `"`)
	msg := e.Message
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	ae := adapter.NewError(classify(status), status, codeStr, msg)
	if d := parseSeconds(e.RetryAfter); d > 0 {
		ae.RetryAfter = d
	}
	return ae
}

func classify(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return adapter.ErrConfig
	case status == http.StatusTooManyRequests:
		return adapter.ErrRetryable
	case status >= 500:
		return adapter.ErrRetryable
	case status >= 400:
		return adapter.ErrInvalid
	default:
		return adapter.ErrRetryable
	}
}

// tokenErrCode 识别 botgo token source 的业务错误（"100007.appid invalid"）。
func tokenErrCode(s string) (string, bool) {
	code, _, ok := strings.Cut(strings.TrimSpace(s), ".")
	if !ok || len(code) != 6 {
		return "", false
	}
	if _, err := strconv.Atoi(code); err != nil {
		return "", false
	}
	return code, true
}

// --- Retry-After 透传 ---

type retryAfterKey struct{}

type retryAfter struct{ d time.Duration }

func (r *retryAfter) duration() time.Duration {
	if r == nil {
		return 0
	}
	return r.d
}

func init() {
	// 全局响应过滤器：把 Retry-After 头塞回本次请求的 ctx，供 wrapError 使用。
	openapi.RegisterRespFilter("notifyhub_qq_retry_after", func(req *http.Request, resp *http.Response) error {
		if req == nil || resp == nil {
			return nil
		}
		h := strings.TrimSpace(resp.Header.Get("Retry-After"))
		if h == "" {
			return nil
		}
		n, err := strconv.Atoi(h)
		if err != nil || n <= 0 {
			return nil
		}
		if v, ok := req.Context().Value(retryAfterKey{}).(*retryAfter); ok && v != nil {
			v.d = time.Duration(n) * time.Second
		}
		return nil
	})
}

func parseSeconds(raw json.RawMessage) time.Duration {
	if len(raw) == 0 {
		return 0
	}
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return 0
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	return 0
}
