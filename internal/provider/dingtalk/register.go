// 扫码创建钉钉应用（Device Flow 的钉钉变体，与飞书的 registration 同构）。
//
// 用户在钉钉里扫一次码并在手机上确认，钉钉替他「登录 + 建应用」，回给我们：
//
//	client_id     = 应用的 Client ID（旧称 AppKey，ding 开头）
//	client_secret = 应用的 Client Secret（旧称 AppSecret）
//
// 这两个值就是 profile 里要的 app_key / app_secret，所以扫码之后表单可以直接
// 保存并试发，不必再去开发者后台抄一遍。
//
// 协议要点（都在 oapi.dingtalk.com，与 api.dingtalk.com 的 code/message 信封不同，
// 这里用的是 errcode/errmsg）：
//   - POST /app/registration/init  {"source": ...}       → nonce（5 分钟有效）
//   - POST /app/registration/begin {"nonce": ...}        → device_code / user_code /
//     verification_uri_complete / expires_in / interval
//   - POST /app/registration/poll  {"device_code": ...}  → status: WAITING | CREATING |
//     SUCCESS | FAIL | EXPIRED，SUCCESS 时才带 client_id / client_secret
//
// 注意 status 不是只有上面这几个：真实链路里手机扫完会先回 SCANNED 之类的
// 文档未列中间态，所以判决一律以「有没有带凭证」为准，状态名只用来提前结束
// 明确失败（见 settlePoll）。
//
// 三个「坑」都已踩过并在这里处理：
//  1. poll 的 interval 是 2 秒，必须照它给的节奏问，问太急会拿到 WAITING 之外的失败；
//  2. 失败信息在 fail_reason 里，且 device_code 失效时它长得像
//     "invalid device_code: invalid device_code"，这种只能让用户重新出码，
//     不能当成「再等等」；
//  3. 钉钉的 device_code 有效期是 2 小时，但没人会对着二维码等两小时——
//     本地按 15 分钟收口，超时文案直接让用户重新生成。
package dingtalk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	// defaultRegBase 是注册接口所在的域名；私有化部署可用
	// NH_DINGTALK_REGISTRATION_BASE 覆盖，联调时指向本地假服务。
	defaultRegBase = "https://oapi.dingtalk.com"
	// defaultRegSource 是钉钉侧的接入来源标识。换掉它等于换一个「建应用」入口，
	// 所以默认沿用 openClaw 桥（与 astrBot 一致），不要随手改。
	defaultRegSource = "DING_DWS_CLAW"

	// regTimeout 本地等待上限。钉钉给的 expires_in 是 7200 秒，按 2 秒一次问
	// 就是 3600 次请求，纯属浪费——15 分钟足够一个人掏出手机。
	regTimeout = 15 * time.Minute
	// regInterval 是 begin 没给 interval 时的兜底节奏。
	regInterval = 2 * time.Second
	// regQRSize 二维码边长（像素）。
	regQRSize = 320
	// maxRegSessions 同时存在的扫码会话上限，防止反复点击堆内存。
	maxRegSessions = 32
	// regMaxErr 连续上游失败多少次判定为错误。
	regMaxErr = 3
)

// 会话状态（对前端暴露的取值），与飞书插件保持同一套字符串，
// 前端那套 data-stage 动画可以直接复用。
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

// regResp 是注册接口的公共响应壳。
//
// 三个 action 共用一个结构：多出来的字段谁有谁填，缺的都是零值。
// SUCCESS 里除 client_id / client_secret 之外的字段（user_id / nick 等）属于
// 钉钉可能给也可能不给的信息，能拿到就拿来做提示，拿不到也不影响主流程。
type regResp struct {
	Errcode  int    `json:"errcode"`
	Errmsg   string `json:"errmsg"`
	Nonce    string `json:"nonce"`
	Device   string `json:"device_code"`
	UserCode string `json:"user_code"`
	Verify   string `json:"verification_uri"`
	VerifyAt string `json:"verification_uri_complete"`
	Expires  int    `json:"expires_in"`
	Interval int    `json:"interval"`

	Status    string `json:"status"`
	ClientID  string `json:"client_id"`
	ClientSec string `json:"client_secret"`
	// 个别网关版本回驼峰命名，做一层兜底；snake_case 有值时以它为准。
	ClientIDCamel  string `json:"clientId"`
	ClientSecCamel string `json:"clientSecret"`
	FailReason     string `json:"fail_reason"`
	UserID         string `json:"user_id"`
	UnionID        string `json:"union_id"`
	Nick           string `json:"nick"`
	RobotCode      string `json:"robot_code"`
}

// credentials 取应用凭证，兼容 snake_case 与驼峰两种命名。
// 扫码成功后凭证是唯一的产出，命名上不该让一次扫码白费。
func (r regResp) credentials() (string, string) {
	id, sec := strings.TrimSpace(r.ClientID), strings.TrimSpace(r.ClientSec)
	if id == "" {
		id = strings.TrimSpace(r.ClientIDCamel)
	}
	if sec == "" {
		sec = strings.TrimSpace(r.ClientSecCamel)
	}
	return id, sec
}

// RegStart 是一次扫码的对外快照。
type RegStart struct {
	ID       string
	QRURL    string
	QRPNG    string
	UserCode string
	Interval string
	Expires  int
}

// regResult 是会话的对外快照。
type regResult struct {
	Status string
	// Progress 是最近一次 poll 看到的原始状态（WAITING / SCANNED / CREATING …），
	// 仅用于给前端一句「现在走到哪一步了」，不参与判决。
	Progress  string
	AppKey    string
	AppSecret string
	UserID    string
	UnionID   string
	Nick      string
	RobotCode string
	Message   string
}

// Registrar 管理扫码会话。扫码前还没有凭证，无法按应用去重，
// 只靠 maxRegSessions 与超时回收兜底。
type Registrar struct {
	base   string
	source string
	hc     *http.Client
	// timeout / interval 可注入，测试里调小到毫秒级。
	timeout  time.Duration
	interval time.Duration

	mu       sync.Mutex
	sessions map[string]*regSession
	now      func() time.Time
}

type regSession struct {
	id     string
	device string
	// interval 是本次会话的轮询节奏：begin 返回的 interval 优先。
	interval time.Duration
	cancel   context.CancelFunc

	mu         sync.Mutex
	status     string
	lastStatus string
	appKey     string
	appSec     string
	userID     string
	unionID    string
	nick       string
	robotCode  string
	msg        string
	endedAt    time.Time
}

// NewRegistrar 创建 Registrar。base 为空时用开放平台默认域名；
// NH_DINGTALK_REGISTRATION_BASE / NH_DINGTALK_REGISTRATION_SOURCE 可覆盖，便于联调。
func NewRegistrar(hc *http.Client, base string) *Registrar {
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if env := strings.TrimRight(strings.TrimSpace(os.Getenv("NH_DINGTALK_REGISTRATION_BASE")), "/"); env != "" {
		base = env
	}
	if base == "" {
		base = defaultRegBase
	}
	src := strings.TrimSpace(os.Getenv("NH_DINGTALK_REGISTRATION_SOURCE"))
	if src == "" {
		src = defaultRegSource
	}
	return &Registrar{
		base:     base,
		source:   src,
		hc:       hc,
		timeout:  regTimeout,
		interval: regInterval,
		sessions: map[string]*regSession{},
		now:      time.Now,
	}
}

// Start 发起一次创建：init 换 nonce、begin 换二维码，然后后台按 interval 轮询。
func (r *Registrar) Start(ctx context.Context) (RegStart, error) {
	r.prune()
	if r.count() >= maxRegSessions {
		return RegStart{}, errors.New("同时进行的扫码任务过多，请稍后重试")
	}

	// init 只用来换 nonce，但它的 nonce 有 5 分钟有效期，紧接着就要用掉。
	initRes, err := r.call(ctx, "/app/registration/init", map[string]string{"source": r.source})
	if err != nil {
		return RegStart{}, fmt.Errorf("无法发起扫码创建：%w", err)
	}
	nonce := strings.TrimSpace(initRes.Nonce)
	if nonce == "" {
		return RegStart{}, errors.New("钉钉未返回 nonce，无法发起扫码创建")
	}

	begin, err := r.call(ctx, "/app/registration/begin", map[string]string{"nonce": nonce})
	if err != nil {
		return RegStart{}, fmt.Errorf("钉钉拒绝了创建请求：%w", err)
	}
	device := strings.TrimSpace(begin.Device)
	qrURL := strings.TrimSpace(begin.VerifyAt)
	if qrURL == "" {
		qrURL = strings.TrimSpace(begin.Verify)
	}
	if device == "" || qrURL == "" {
		return RegStart{}, errors.New("钉钉未返回完整的创建会话（缺少 device_code 或二维码地址）")
	}

	// interval 照上游给的走；上游没给才用本地默认值（测试里会把它调到毫秒级）。
	iv := r.interval
	if begin.Interval > 0 {
		iv = time.Duration(begin.Interval) * time.Second
		// 钉钉若给出 0/负数会变成忙等，这里兜一层下限。
		if iv < time.Second {
			iv = time.Second
		}
	}
	secs := int(iv / time.Second)
	if secs < 1 {
		secs = 1
	}

	png, err := qrcode.Encode(qrURL, qrcode.Medium, regQRSize)
	if err != nil {
		return RegStart{}, err
	}

	ttl := r.timeout
	if begin.Expires > 0 {
		if d := time.Duration(begin.Expires) * time.Second; d < ttl {
			ttl = d
		}
	}

	id := newRegID()
	runCtx, cancel := context.WithTimeout(context.Background(), ttl)
	s := &regSession{id: id, device: device, interval: iv, cancel: cancel, status: StatusRunning}

	r.mu.Lock()
	r.sessions[id] = s
	r.mu.Unlock()

	go r.run(runCtx, s)

	return RegStart{
		ID:       id,
		QRURL:    qrURL,
		QRPNG:    "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		UserCode: strings.TrimSpace(begin.UserCode),
		Interval: strconv.Itoa(secs),
		Expires:  int(ttl / time.Second),
	}, nil
}

// Get 返回会话当前状态；成功后带 app_key / app_secret。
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
		Status: s.status, Progress: s.lastStatus,
		AppKey: s.appKey, AppSecret: s.appSec,
		UserID: s.userID, UnionID: s.unionID, Nick: s.nick,
		RobotCode: s.robotCode, Message: s.msg,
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

// run 按 interval 轮询，直到 SUCCESS / FAIL / 超时 / 取消。
//
// 先等一个间隔再问：用户刚看到二维码就立刻 poll 必然是 WAITING，白打一次请求。
func (r *Registrar) run(ctx context.Context, s *regSession) {
	iv := s.interval
	timer := time.NewTimer(iv)
	defer timer.Stop()

	fails := 0
	for {
		select {
		case <-ctx.Done():
			// 超时也可能是「用户扫了、但钉钉迟迟不回终态」，带上最近状态才好判断。
			s.finishIfRunning(StatusTimeout, s.timeoutMsg(regTimeoutMsg))
			return
		case <-timer.C:
			res, err := r.call(ctx, "/app/registration/poll", map[string]string{"device_code": s.device})
			if err != nil {
				// 刚好在发请求时撞上截止时间：这是超时，不是「轮询失败」，
				// 否则用户会看到一句 context deadline exceeded。
				if ctx.Err() != nil {
					s.finishIfRunning(StatusTimeout, s.timeoutMsg(regTimeoutMsg))
					return
				}
				// 轮询本身失败（网络/5xx）先重试几次，别让一次抖动毁掉整个扫码。
				if fails++; fails >= regMaxErr {
					s.finishIfRunning(StatusError, "轮询钉钉失败："+err.Error())
					return
				}
				timer.Reset(iv)
				continue
			}
			fails = 0
			if r.settlePoll(s, res, iv, timer) {
				return
			}
		}
	}
}

// settlePoll 处理一次 poll 结果，返回 true 表示会话已到终态可以退出。
//
// 这里刻意**不**用「状态名白名单」判决：钉钉在这条链路上会吐出一批
// 文档里没写的中间态（实测手机上扫完、正在建应用时会回 SCANNED 之类的值），
// 早期版本把它们归到「未知状态」直接判错，用户手机上明明建好了应用、
// 页面上却报「钉钉返回未知状态：SCANNED」——白等一场还得重扫。
//
// 所以判决顺序改成：
//  1. 只要带回 client_id + client_secret，就是成功，不管 status 叫什么；
//  2. 明确的终态才结束（SUCCESS 无凭证 / EXPIRED / FAIL / 取消）；
//  3. 其余一律当「还在走」，继续轮询到超时，并把最近状态记下来，
//     超时文案带上它，排查时不用猜。
func (r *Registrar) settlePoll(s *regSession, res regResp, iv time.Duration, timer *time.Timer) bool {
	status := strings.ToUpper(strings.TrimSpace(res.Status))

	id, sec := res.credentials()
	if id != "" && sec != "" {
		s.finishFound(res)
		return true
	}

	switch status {
	case "SUCCESS":
		s.finishIfRunning(StatusError, "扫码完成但钉钉没有下发 Client ID / Secret，请重新扫码")
		return true

	case "EXPIRED", "TIMEOUT":
		s.finishIfRunning(StatusTimeout, "二维码已过期，请重新生成")
		return true

	case "FAIL", "FAILED":
		if isExpiredReason(res.FailReason) {
			s.finishIfRunning(StatusTimeout, "二维码已失效，请重新生成")
			return true
		}
		s.finishIfRunning(StatusError, "钉钉返回失败："+regReason(res))
		return true

	case "CANCELED", "CANCELLED", "REJECTED", "DENIED":
		// 用户在手机上点了取消：这不是故障，重新出码就行，但要让用户知道
		// 是他的操作结束了流程，而不是页面卡住了。
		s.finishIfRunning(StatusError, "已在手机上取消创建，请重新扫码")
		return true
	}

	s.noteStatus(status)
	timer.Reset(iv)
	return false
}

const regTimeoutMsg = "等待扫码超时。请确认手机钉钉已登录，并在确认页完成创建"

// call 发一次注册请求。响应是 errcode/errmsg 信封（不是 v1.0 的 code/message），
// 所以不能走 apiClient.do。
func (r *Registrar) call(ctx context.Context, path string, payload map[string]string) (regResp, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return regResp{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+path, bytes.NewReader(raw))
	if err != nil {
		return regResp{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := r.hc.Do(req)
	if err != nil {
		return regResp{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))

	var out regResp
	if err := json.Unmarshal(body, &out); err != nil {
		return regResp{}, &apiError{HTTPStatus: resp.StatusCode, Msg: "响应不是合法 JSON：" + snippet(body)}
	}
	if out.Errcode != 0 || resp.StatusCode >= 400 {
		msg := strings.TrimSpace(out.Errmsg)
		if msg == "" {
			msg = snippet(body)
		}
		return out, &apiError{
			Code:       "errcode." + strconv.Itoa(out.Errcode),
			Msg:        msg,
			HTTPStatus: resp.StatusCode,
		}
	}
	return out, nil
}

// isExpiredReason 判断 FAIL 是否其实是「码失效」——这类只能重新出码，
// 让用户继续等下去只会更困惑。
func isExpiredReason(reason string) bool {
	low := strings.ToLower(reason)
	return strings.Contains(low, "expired") ||
		strings.Contains(low, "device_code") ||
		strings.Contains(low, "过期")
}

// regReason 取失败原因：钉钉偶尔给出空串，别让前端看到空白的红字。
func regReason(res regResp) string {
	if r := strings.TrimSpace(res.FailReason); r != "" {
		return r
	}
	if r := strings.TrimSpace(res.Errmsg); r != "" {
		return r
	}
	return "未知原因"
}

// noteStatus 记住最近一次 poll 的原始状态，只用于展示与排查。
func (s *regSession) noteStatus(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v = strings.TrimSpace(v); v != "" {
		s.lastStatus = v
	}
}

// timeoutMsg 在超时文案后补一句最近状态：显示「最近状态：SCANNED」
// 比一句干巴巴的「超时」有用得多——用户能看出是扫码那步没被确认，还是钉钉没往下走。
func (s *regSession) timeoutMsg(base string) string {
	s.mu.Lock()
	last := s.lastStatus
	s.mu.Unlock()
	if last == "" {
		return base
	}
	return base + "（最近状态：" + last + "）"
}

// newRegID 生成 16 位十六进制随机 id。
func newRegID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "d" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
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

// finishFound 写入成功态，并清掉 device_code（已消费，留着只会误用）。
func (s *regSession) finishFound(res regResp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != StatusRunning {
		return
	}
	s.status = StatusFound
	s.appKey, s.appSec = res.credentials()
	s.userID = strings.TrimSpace(res.UserID)
	s.unionID = strings.TrimSpace(res.UnionID)
	s.nick = strings.TrimSpace(res.Nick)
	s.robotCode = strings.TrimSpace(res.RobotCode)
	s.device = ""
	s.endedAt = time.Now()
}
