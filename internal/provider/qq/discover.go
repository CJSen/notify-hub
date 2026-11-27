// 通过一条临时 WebSocket 连接捕获 QQ 官方机器人的 openid：
// 引导用户私聊机器人 / 在群里 @机器人 发一条消息，从上报事件里取出 openid 后立即断开。

package qq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tencent-connect/botgo"
	"github.com/tencent-connect/botgo/token"
)

const (
	// DefaultTimeout 单次发现会话的存活上限（含建连与等待消息）。
	DefaultTimeout = 120 * time.Second
	// keepResultFor 终态结果保留时长，供前端最后一次轮询取走。
	keepResultFor = 60 * time.Second
	// gatewayTimeout 取网关地址 / 取 token 的超时。
	gatewayTimeout = 10 * time.Second

	// intentGroupAndC2C = GROUP_AND_C2C_EVENT（1<<25）
	intentGroupAndC2C = 1 << 25

	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatAck   = 11
)

// 会话状态。
const (
	StatusRunning  = "running"
	StatusFound    = "found"
	StatusTimeout  = "timeout"
	StatusCanceled = "canceled"
	StatusError    = "error"
)

var (
	// ErrBusy 同一 appID 已有进行中的发现会话。
	ErrBusy = errors.New("discover_busy")
	// ErrNotFound 会话不存在（或已回收）。
	ErrNotFound = errors.New("discover_not_found")
	// ErrInvalid 入参不合法。
	ErrInvalid = errors.New("discover_invalid")
)

// Discoverer 管理发现会话；同一 appID 同时只允许一个会话。
type Discoverer struct {
	mu      sync.Mutex
	timeout time.Duration

	sessions map[string]*session
	byApp    map[string]string // appID -> session id

	// gateway 取网关地址 + access token；单测可替换（botgo 硬编码域名，不便 mock）。
	gateway func(ctx context.Context, appID, secret string) (wsURL, accessToken string, err error)
}

func NewDiscoverer() *Discoverer {
	return &Discoverer{
		timeout:  DefaultTimeout,
		sessions: map[string]*session{},
		byApp:    map[string]string{},
		gateway:  botgoGateway,
	}
}

// SetTimeout 调整会话存活上限（主要给测试用）。
func (m *Discoverer) SetTimeout(d time.Duration) {
	if d > 0 {
		m.mu.Lock()
		m.timeout = d
		m.mu.Unlock()
	}
}

type session struct {
	id        string
	appID     string
	channelID string
	want      string // 期望的 target_type：group | c2c

	mu     sync.Mutex
	status string
	openid string
	got    string // 实际命中的 target_type
	msg    string

	cancel context.CancelFunc
	done   chan struct{}
}

// botgoGateway 用 botgo 的 token source 取 access token，再取 WS 接入点。
func botgoGateway(ctx context.Context, appID, secret string) (string, string, error) {
	ts := token.NewQQBotTokenSource(&token.QQBotCredentials{AppID: appID, AppSecret: secret})
	tk, err := ts.Token()
	if err != nil {
		return "", "", fmt.Errorf("获取 access_token 失败，请检查 AppID / AppSecret（%s）", err.Error())
	}
	api := botgo.NewOpenAPI(appID, ts).WithTimeout(gatewayTimeout)
	ap, err := api.WS(ctx, nil, "")
	if err != nil {
		return "", "", fmt.Errorf("获取 WS 网关地址失败（%s）", err.Error())
	}
	if ap == nil || strings.TrimSpace(ap.URL) == "" {
		return "", "", errors.New("网关地址为空")
	}
	return ap.URL, tk.AccessToken, nil
}

// Start 开启一次发现会话。
// ctx 只用于入参校验：会话本身绑定 Discoverer 的超时，不受 HTTP 请求生命周期影响。
func (m *Discoverer) Start(ctx context.Context, appID, secret, targetType, channelID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	appID = strings.TrimSpace(appID)
	secret = strings.TrimSpace(secret)
	targetType = strings.TrimSpace(targetType)
	if targetType == "" {
		targetType = "group"
	}
	if targetType != "group" && targetType != "c2c" {
		return "", ErrInvalid
	}
	if appID == "" || secret == "" {
		return "", ErrInvalid
	}

	m.mu.Lock()
	if id, ok := m.byApp[appID]; ok {
		if s := m.sessions[id]; s != nil && s.running() {
			m.mu.Unlock()
			return "", ErrBusy
		}
		delete(m.byApp, appID)
	}
	id := newID()
	runCtx, cancel := context.WithTimeout(context.Background(), m.timeout)
	s := &session{
		id: id, appID: appID, channelID: strings.TrimSpace(channelID), want: targetType,
		status: StatusRunning, cancel: cancel, done: make(chan struct{}),
	}
	m.sessions[id] = s
	m.byApp[appID] = id
	m.mu.Unlock()

	go m.run(runCtx, s, appID, secret)
	return id, nil
}

// Get 查询会话状态；终态 error 时通过 err 返回原因。
func (m *Discoverer) Get(id string) (status, openid, targetType string, err error) {
	m.mu.Lock()
	s := m.sessions[strings.TrimSpace(id)]
	m.mu.Unlock()
	if s == nil {
		return "", "", "", ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusError {
		return s.status, "", "", errors.New(s.msg)
	}
	return s.status, s.openid, s.got, nil
}

// Close 关闭全部进行中的会话（进程退出时调用，避免连接悬空）。
func (m *Discoverer) Close() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id, s := range m.sessions {
		if s.running() {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Cancel(id)
	}
}

// Cancel 取消会话并等待协程退出（连接一定会关闭）。
func (m *Discoverer) Cancel(id string) error {
	m.mu.Lock()
	s := m.sessions[strings.TrimSpace(id)]
	m.mu.Unlock()
	if s == nil {
		return ErrNotFound
	}
	s.finish(StatusCanceled, "", "", "")
	s.cancel()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

func (m *Discoverer) run(ctx context.Context, s *session, appID, secret string) {
	defer close(s.done)
	defer s.cancel()
	defer m.release(s)

	wsURL, accessToken, err := m.gateway(ctx, appID, secret)
	if err != nil {
		s.finish(StatusError, "", "", scrub(err.Error(), secret))
		return
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		s.finish(StatusError, "", "", "连接 QQ 网关失败")
		return
	}
	defer conn.Close()

	// ctx 结束时关闭连接，让阻塞中的 ReadMessage 立刻返回。
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	var (
		writeMu sync.Mutex // gorilla Conn 只允许一个并发写者，Identify/心跳共用
		readErr error
		// 命中结果与鉴权失败原因，都在关连接之后再落终态
		foundOpenID string
		foundType   string
		authFailed  bool
	)

	// 心跳独立协程：按网关给定间隔定时写 op1。
	// gorilla 的 ReadMessage 一旦返回错误即为永久错误（后续调用只会重放同一错误，
	// 并在累计 1000 次后 panic），因此绝不能靠"读超时后 continue 重读"来驱动心跳；
	// 读循环只读、遇错即退，连接保活交给这里的写协程，ctx 结束由上方 goroutine 关闭连接唤醒读。
	write := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}
	heartbeatDone := make(chan struct{})
	defer close(heartbeatDone)

loop:
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			readErr = err
			break loop
		}

		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			continue
		}

		switch p.Op {
		case opHello:
			var hello struct {
				HeartbeatInterval int `json:"heartbeat_interval"`
			}
			_ = json.Unmarshal(p.Data, &hello)
			if err := write(identifyPayload(accessToken)); err != nil {
				readErr = err
				break loop
			}
			hbInterval := time.Duration(hello.HeartbeatInterval) * time.Millisecond
			if hbInterval <= 0 {
				hbInterval = 30 * time.Second
			}
			go func() {
				t := time.NewTicker(hbInterval)
				defer t.Stop()
				for {
					select {
					case <-heartbeatDone:
						return
					case <-t.C:
						if err := write(map[string]any{"op": opHeartbeat, "d": nil}); err != nil {
							return
						}
					}
				}
			}()
		case opHeartbeatAck:
			continue
		case opDispatch:
			openid, typ, ok := matchEvent(p)
			if !ok || typ != s.want {
				continue // 事件类型不匹配：忽略并继续等
			}
			foundOpenID, foundType = openid, typ
			break loop
		case opReconnect, opInvalidSession:
			authFailed = true
			break loop
		}
	}

	// 任何终态都先把连接关掉，再对外暴露状态（前端据此认为"连接已释放"）。
	_ = conn.Close()

	switch {
	case foundOpenID != "":
		s.finish(StatusFound, foundOpenID, foundType, "")
	case authFailed:
		s.finish(StatusError, "", "", "QQ 网关鉴权失败，请检查 AppID / AppSecret 与事件订阅权限")
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.finish(StatusTimeout, "", "", "")
	case ctx.Err() != nil:
		s.finish(StatusCanceled, "", "", "")
	case readErr != nil:
		s.finish(StatusError, "", "", scrub("WS 连接异常: "+readErr.Error(), secret))
	}
}

// release 释放 appID 占用，并在保留期后回收会话。
func (m *Discoverer) release(s *session) {
	m.mu.Lock()
	if m.byApp[s.appID] == s.id {
		delete(m.byApp, s.appID)
	}
	m.mu.Unlock()

	time.AfterFunc(keepResultFor, func() {
		m.mu.Lock()
		if cur, ok := m.sessions[s.id]; ok && cur == s {
			delete(m.sessions, s.id)
		}
		m.mu.Unlock()
	})
}

func (s *session) running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status == StatusRunning
}

// finish 只在仍处于 running 时生效，保证先到的终态（含 Cancel）不被覆盖。
func (s *session) finish(status, openid, gotType, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != StatusRunning {
		return
	}
	s.status = status
	s.openid = openid
	s.got = gotType
	s.msg = msg
}

type payload struct {
	Op   int             `json:"op"`
	Type string          `json:"t"`
	Data json.RawMessage `json:"d"`
}

// identifyPayload op2 鉴权：token 前缀必须是 "QQBot "，intents 订阅群/C2C 事件。
func identifyPayload(accessToken string) map[string]any {
	return map[string]any{
		"op": opIdentify,
		"d": map[string]any{
			"token":      "QQBot " + accessToken,
			"intents":    intentGroupAndC2C,
			"shard":      []int{0, 1},
			"properties": map[string]any{},
		},
	}
}

// matchEvent 从群 @ / C2C 消息事件里取 openid。
func matchEvent(p payload) (openid, targetType string, ok bool) {
	switch p.Type {
	case "GROUP_AT_MESSAGE_CREATE":
		var d struct {
			GroupOpenID string `json:"group_openid"`
		}
		if err := json.Unmarshal(p.Data, &d); err == nil && d.GroupOpenID != "" {
			return d.GroupOpenID, "group", true
		}
	case "C2C_MESSAGE_CREATE":
		var d struct {
			Author struct {
				UserOpenID string `json:"user_openid"`
			} `json:"author"`
		}
		if err := json.Unmarshal(p.Data, &d); err == nil && d.Author.UserOpenID != "" {
			return d.Author.UserOpenID, "c2c", true
		}
	}
	return "", "", false
}

// scrub 兜底：错误信息里不允许带出 secret。
func scrub(msg, secret string) string {
	if secret = strings.TrimSpace(secret); secret != "" {
		msg = strings.ReplaceAll(msg, secret, "***")
	}
	return msg
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fallbackID()
	}
	return hex.EncodeToString(b)
}

func fallbackID() string {
	return hex.EncodeToString([]byte(time.Now().Format("20060102150405.000000000")))
}
