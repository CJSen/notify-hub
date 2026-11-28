// 扫码创建飞书应用（OAuth 2.0 Device Flow 的应用注册变体）。
//
// 用户在飞书里扫一次码，就能同时拿到三样东西：
//
//	client_id     = 应用 App ID（cli_ 开头）
//	client_secret = 应用 App Secret
//	user_info.open_id = 扫码人自己的 open_id
//
// 第三个是最关键的：有了它，单聊（p2p）不需要事件订阅、不需要用户先给机器人
// 发一句话，扫码即可直发——这一点比 QQ 通道「开临时 WebSocket 抓一条消息」
// 要省事得多。所以本插件的默认目标类型是单聊，群聊才需要额外的「选择群」。
//
// 协议要点（与 open.feishu.cn 的 /open-apis/* 不同，这里不是 code/msg 信封）：
//   - 表单编码，action=init / begin / poll；
//   - begin 的 archetype=PersonalAgent 决定创建哪类应用，
//     request_user_info 只接受白名单值（"open_id tenant_brand"，多写一个词就整单失败）；
//   - poll 未完成时返回 error=authorization_pending，需要按 interval 继续问；
//   - 同一用户重复走一遍流程，飞书返回的是同一个应用（幂等，不会堆出一堆应用）。
package feishu_bot

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	// defaultAccountsBase 是账号域，与 open-apis 分开：国际版要用 accounts.larksuite.com。
	defaultAccountsBase = "https://accounts.feishu.cn"
	// registerTimeout 单次创建会话的存活上限。飞书给 device_code 的有效期是 1 小时，
	// 这里收到 10 分钟就收——让人对着二维码挂一小时不是好体验。
	registerTimeout = 10 * time.Minute
	// registerInterval 是缺省轮询间隔；begin 返回的 interval 优先。
	registerInterval = 5 * time.Second
	// registerQRSize 二维码边长（像素）。
	registerQRSize = 320
	// maxRegSessions 同时存在的创建会话上限，防止反复点击堆内存。
	maxRegSessions = 32
	// regMaxErr 连续上游失败多少次判定为错误。
	regMaxErr = 3
	// regArchetype 决定创建的应用形态；PersonalAgent 自带发消息与读群权限。
	regArchetype = "PersonalAgent"
	// regUserInfo 只能取白名单里的字段，见文件头注释。
	regUserInfo = "open_id tenant_brand"
)

// 会话状态（对前端暴露的取值）。
const (
	StatusRunning  = "running"
	StatusFound    = "found"
	StatusTimeout  = "timeout"
	StatusCanceled = "canceled"
	StatusError    = "error"
)

// keepResultFor 终态结果保留时长，供前端最后一次轮询取走。
const keepResultFor = 60 * time.Second

// ErrNotFound 会话不存在（或已被回收）。
var ErrNotFound = errors.New("session_not_found")

// newID 生成 16 位十六进制随机 id。
func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "d" + time.Now().Format("20060102150405")
	}
	return hex.EncodeToString(b[:])
}

// regResult 是创建会话的对外快照。
type regResult struct {
	Status    string
	AppID     string
	AppSecret string
	OpenID    string
	Message   string
}

// Registrar 管理创建会话。扫码前还不知道 app_id，因此不按应用去重，
// 只靠 maxRegSessions 与超时回收兜底。
type Registrar struct {
	accountsBase string
	hc           *http.Client
	timeout      time.Duration
	interval     time.Duration

	mu       sync.Mutex
	sessions map[string]*regSession
	now      func() time.Time
}

type regSession struct {
	id         string
	deviceCode string
	interval   time.Duration
	cancel     context.CancelFunc

	mu        sync.Mutex
	status    string
	appID     string
	appSecret string
	openID    string
	msg       string
	endedAt   time.Time
}

// NewRegistrar 创建 Registrar。openBase 用来推导账号域（国际版自动换域名），
// 也可用 NH_FEISHU_ACCOUNTS_BASE 直接覆盖，便于联调。
func NewRegistrar(hc *http.Client, openBase string) *Registrar {
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("NH_FEISHU_ACCOUNTS_BASE")), "/")
	if base == "" {
		base = defaultAccountsBase
		if strings.Contains(openBase, "larksuite") {
			base = "https://accounts.larksuite.com"
		}
	}
	return &Registrar{
		accountsBase: base,
		hc:           hc,
		timeout:      registerTimeout,
		interval:     registerInterval,
		sessions:     map[string]*regSession{},
		now:          time.Now,
	}
}

// Start 发起一次创建：先 init 探协议、再 begin 拿二维码，然后后台轮询。
func (r *Registrar) Start(ctx context.Context) (id, qrURL, qrPNG, interval string, err error) {
	r.prune()
	if r.count() >= maxRegSessions {
		return "", "", "", "", errors.New("同时进行的扫码任务过多，请稍后重试")
	}

	// init 只用来提前暴露「协议/域名不对」这类问题，代价一次请求。
	if _, err := r.call(ctx, "init", nil); err != nil {
		return "", "", "", "", err
	}

	begin, err := r.call(ctx, "begin", map[string]string{
		"archetype":         regArchetype,
		"auth_method":       "client_secret",
		"request_user_info": regUserInfo,
	})
	if err != nil {
		return "", "", "", "", err
	}
	if e := regErr(begin); e != "" {
		return "", "", "", "", fmt.Errorf("飞书拒绝了创建请求：%s", regErrDesc(begin))
	}

	deviceCode := regStr(begin, "device_code")
	qrURL = regStr(begin, "verification_uri_complete")
	if deviceCode == "" || qrURL == "" {
		return "", "", "", "", errors.New("飞书未返回完整的创建会话（缺少 device_code 或二维码地址）")
	}

	iv := r.interval
	if v, ok := begin["interval"].(float64); ok && v >= 1 {
		iv = time.Duration(v) * time.Second
	}

	png, err := qrcode.Encode(qrURL, qrcode.Medium, registerQRSize)
	if err != nil {
		return "", "", "", "", err
	}

	sid := newID()
	runCtx, cancel := context.WithTimeout(context.Background(), r.timeout)
	s := &regSession{id: sid, deviceCode: deviceCode, interval: iv, cancel: cancel, status: StatusRunning}

	r.mu.Lock()
	r.sessions[sid] = s
	r.mu.Unlock()

	go r.run(runCtx, s)
	return sid, qrURL, "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		strconv.Itoa(int(iv / time.Second)), nil
}

// Get 返回会话当前状态；成功后带 App ID / App Secret / open_id。
func (r *Registrar) Get(id string) (regResult, error) {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return regResult{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return regResult{
		Status: s.status, AppID: s.appID, AppSecret: s.appSecret,
		OpenID: s.openID, Message: s.msg,
	}, nil
}

// Cancel 主动结束会话（关闭弹窗时调用）。
func (r *Registrar) Cancel(id string) error {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return ErrNotFound
	}
	s.finishIfRunning(StatusCanceled, "已取消")
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

// Close 结束全部会话，进程退出时调用。
func (r *Registrar) Close() {
	r.mu.Lock()
	all := make([]*regSession, 0, len(r.sessions))
	for _, s := range r.sessions {
		all = append(all, s)
	}
	r.sessions = map[string]*regSession{}
	r.mu.Unlock()
	for _, s := range all {
		if s.cancel != nil {
			s.cancel()
		}
	}
}

// run 按 interval 轮询，直到拿到凭证、超时或被取消。
//
// 先等一个间隔再问：用户刚看到二维码就立刻 poll 必然是 authorization_pending，
// 白打一次请求。
func (r *Registrar) run(ctx context.Context, s *regSession) {
	iv := s.interval
	timer := time.NewTimer(iv)
	defer timer.Stop()

	fails := 0
	for {
		select {
		case <-ctx.Done():
			s.finishIfRunning(StatusTimeout, regTimeoutMsg)
			return
		case <-timer.C:
			res, err := r.call(ctx, "poll", map[string]string{"device_code": s.deviceCode})
			if err != nil {
				if fails++; fails >= regMaxErr {
					s.finishIfRunning(StatusError, "轮询飞书失败："+err.Error())
					return
				}
				timer.Reset(iv)
				continue
			}
			fails = 0

			if e := regErr(res); e != "" {
				switch e {
				case "authorization_pending":
					timer.Reset(iv)
					continue
				case "slow_down":
					// 飞书要求降频：按规范把间隔拉长 5s 再来。
					iv += 5 * time.Second
					timer.Reset(iv)
					continue
				case "expired_token":
					s.finishIfRunning(StatusTimeout, "二维码已过期，请重新生成")
					return
				case "access_denied":
					s.finishIfRunning(StatusError, "已在飞书端取消授权")
					return
				default:
					s.finishIfRunning(StatusError, "飞书返回错误："+regErrDesc(res))
					return
				}
			}

			appID := regStr(res, "client_id")
			secret := regStr(res, "client_secret")
			if appID == "" || secret == "" {
				s.finishIfRunning(StatusError, "飞书未返回应用凭证，请重试")
				return
			}
			openID := ""
			if ui, ok := res["user_info"].(map[string]any); ok {
				openID = regStr(ui, "open_id")
			}
			s.finishFound(appID, secret, openID)
			return
		}
	}
}

const regTimeoutMsg = "等待扫码超时。请确认手机飞书已登录，并确认创建请求（保留 10 分钟）"

// call 发一次注册请求。这个接口不用 code/msg 信封，错误也是 200 里的 error 字段，
// 所以不能走 apiClient.call。
func (r *Registrar) call(ctx context.Context, action string, extra map[string]string) (map[string]any, error) {
	form := url.Values{}
	form.Set("action", action)
	for k, v := range extra {
		form.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		r.accountsBase+"/oauth/v1/app/registration", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := r.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))

	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, &apiError{HTTPStatus: resp.StatusCode, Msg: "响应不是合法 JSON：" + snippet(raw)}
	}
	return out, nil
}

// count 返回现存会话数，用于限流。
func (r *Registrar) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}

// prune 回收终态超过保留时长的会话。
func (r *Registrar) prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for id, s := range r.sessions {
		s.mu.Lock()
		at := s.endedAt
		s.mu.Unlock()
		if !at.IsZero() && now.Sub(at) > keepResultFor {
			delete(r.sessions, id)
		}
	}
}

// finishIfRunning 写入终态；已结束的会话不会被覆盖。
func (s *regSession) finishIfRunning(status, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != StatusRunning {
		return
	}
	s.status = status
	s.msg = msg
	s.endedAt = time.Now()
}

// finishFound 写入成功态，并顺手清掉 device_code（已消费，留着没用）。
func (s *regSession) finishFound(appID, secret, openID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != StatusRunning {
		return
	}
	s.status = StatusFound
	s.appID = appID
	s.appSecret = secret
	s.openID = openID
	s.deviceCode = ""
	s.endedAt = time.Now()
}

func regStr(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func regErr(m map[string]any) string { return regStr(m, "error") }

// regErrDesc 取错误描述；没有描述时退回错误码本身，避免前端看到空字符串。
func regErrDesc(m map[string]any) string {
	if d := regStr(m, "error_description"); d != "" {
		return d
	}
	if e := regErr(m); e != "" {
		return e
	}
	return "未知错误"
}
