// 群 ID 自动发现。
//
// 钉钉没有「列出机器人所在群」的接口，但机器人收到的每条消息里都带
// conversationId——群聊时它就是 openConversationId。所以这里用 Stream 模式
// 临时建一条长连接，等用户在群里 @ 机器人一句，把 ID 捡回来填进表单。
//
// 相比另外两条路（chatId 转换、建群接口），它的好处是不需要额外权限、
// 不动用户已有的群，代价是要建一条 WebSocket 连接（出站，无需公网 IP）。
//
// 生命周期：Start 建连 → 收到群消息立刻收工并关连接 → 超时/取消时同样关闭。
// 连接是临时的，不做自动重连（SDK 默认会重连，关掉的连接会复活，必须显式关掉）。
package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
)

const (
	// discoverTimeout 一次监听的等待上限：够用户切到手机、进群、@ 一句话。
	discoverTimeout = 150 * time.Second
	// discoverConnect 建连超时。SDK 内部 HTTP 5s、WebSocket 握手默认 45s，
	// 这里收口到 12s，免得用户对着「正在连接」干等。
	discoverConnect = 12 * time.Second
	// maxDiscoverSessions 同时监听上限：每条监听占一条 WebSocket 长连接。
	maxDiscoverSessions = 4
)

// 监听状态（对前端暴露的取值）。
const (
	DiscoveryWaiting  = "waiting"
	DiscoveryFound    = "found"
	DiscoveryTimeout  = "timeout"
	DiscoveryCanceled = "canceled"
	DiscoveryError    = "error"
)

// ErrDiscoveryNotFound 监听会话不存在（或已被回收）。
var ErrDiscoveryNotFound = errors.New("discovery_not_found")

// DiscoveryStart 是开始监听后给前端的回执。
type DiscoveryStart struct {
	ID      string
	Expires int
}

// DiscoveryResult 是监听会话的对外快照。
type DiscoveryResult struct {
	Status         string
	ConversationID string
	Title          string
	SenderNick     string
	SenderID       string
	// Hint 是「听到了但不对」的提示，例如收到的是单聊消息。
	Hint    string
	Message string
}

// streamCloser 只保留关闭能力，便于测试替换真实客户端。
type streamCloser interface{ Close() }

// streamConnector 建一条钉钉 Stream 连接，把机器人收到的消息回调出去。
// 默认实现走官方 SDK；测试注入假实现，不真连 WebSocket。
type streamConnector func(ctx context.Context, appKey, appSecret string, onMessage func(*chatbot.BotCallbackDataModel)) (streamCloser, error)

// Discoverer 管理临时的群监听会话。
type Discoverer struct {
	connect streamConnector
	timeout time.Duration
	now     func() time.Time

	mu       sync.Mutex
	sessions map[string]*discoverySession
}

type discoverySession struct {
	id     string
	cancel context.CancelFunc

	mu             sync.Mutex
	status         string
	conversationID string
	title          string
	senderNick     string
	senderID       string
	hint           string
	msg            string
	endedAt        time.Time
}

// NewDiscoverer 创建监听管理器。
func NewDiscoverer() *Discoverer {
	return &Discoverer{
		connect:  connectDingTalkStream,
		timeout:  discoverTimeout,
		now:      time.Now,
		sessions: map[string]*discoverySession{},
	}
}

// Start 建连并开始等待群消息。
//
// 建连是同步的：连不上就当场报错，而不是让前端先看到「正在监听」再失败。
func (d *Discoverer) Start(appKey, appSecret string) (DiscoveryStart, error) {
	d.prune()
	if d.count() >= maxDiscoverSessions {
		return DiscoveryStart{}, errors.New("同时进行的群监听过多，请稍后再试")
	}

	id := newRegID()
	runCtx, cancel := context.WithTimeout(context.Background(), d.timeout)
	s := &discoverySession{id: id, cancel: cancel, status: DiscoveryWaiting}

	d.mu.Lock()
	d.sessions[id] = s
	d.mu.Unlock()

	cli, err := d.connect(runCtx, appKey, appSecret, func(m *chatbot.BotCallbackDataModel) {
		if s.onMessage(m) {
			// 拿到群 ID 就收工；连接由下面的 goroutine 统一关闭。
			cancel()
		}
	})
	if err != nil {
		d.drop(id)
		return DiscoveryStart{}, err
	}

	go func() {
		<-runCtx.Done()
		cli.Close()
		// 只有还在等的会话才写超时；found / canceled 已落终态，不覆盖。
		s.finishIfWaiting(DiscoveryTimeout,
			"没有等到群消息。请确认机器人已加进目标群、在群里 @ 它一句；应用未发布上线时也收不到消息")
	}()

	return DiscoveryStart{ID: id, Expires: int(d.timeout / time.Second)}, nil
}

// Get 返回监听会话的当前状态。
func (d *Discoverer) Get(id string) (DiscoveryResult, error) {
	s := d.lookup(id)
	if s == nil {
		return DiscoveryResult{}, ErrDiscoveryNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return DiscoveryResult{
		Status:         s.status,
		ConversationID: s.conversationID,
		Title:          s.title,
		SenderNick:     s.senderNick,
		SenderID:       s.senderID,
		Hint:           s.hint,
		Message:        s.msg,
	}, nil
}

// Cancel 主动结束监听（关闭弹窗时调用）。
func (d *Discoverer) Cancel(id string) error {
	s := d.lookup(id)
	if s == nil {
		return ErrDiscoveryNotFound
	}
	s.finishIfWaiting(DiscoveryCanceled, "已取消")
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

// Close 结束全部监听，进程退出时调用。
func (d *Discoverer) Close() {
	d.mu.Lock()
	all := make([]*discoverySession, 0, len(d.sessions))
	for _, s := range d.sessions {
		all = append(all, s)
	}
	d.sessions = map[string]*discoverySession{}
	d.mu.Unlock()
	for _, s := range all {
		s.finishIfWaiting(DiscoveryCanceled, "已取消")
		if s.cancel != nil {
			s.cancel()
		}
	}
}

// onMessage 处理一条机器人消息，返回 true 表示已拿到群 ID。
//
// 单聊消息不接收：它的 conversationId 是单聊会话 ID，拿去发群必然失败，
// 所以只记一句提示，让用户知道「听到了，但方向不对」。
func (s *discoverySession) onMessage(m *chatbot.BotCallbackDataModel) bool {
	if m == nil {
		return false
	}
	cid := strings.TrimSpace(m.ConversationId)
	if cid == "" {
		return false
	}
	isGroup := strings.TrimSpace(m.ConversationType) == "2"

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != DiscoveryWaiting {
		return false
	}
	if !isGroup {
		s.hint = "刚收到的是单聊消息。请把机器人加进目标群，在群里 @ 它一句"
		return false
	}
	s.status = DiscoveryFound
	s.conversationID = cid
	s.title = strings.TrimSpace(m.ConversationTitle)
	s.senderNick = strings.TrimSpace(m.SenderNick)
	s.senderID = strings.TrimSpace(m.SenderStaffId)
	s.endedAt = time.Now()
	return true
}

// finishIfWaiting 写终态；已结束的会话不会被覆盖。
func (s *discoverySession) finishIfWaiting(status, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != DiscoveryWaiting {
		return
	}
	s.status = status
	s.msg = msg
	s.endedAt = time.Now()
}

func (d *Discoverer) lookup(id string) *discoverySession {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[id]
}

func (d *Discoverer) drop(id string) {
	d.mu.Lock()
	delete(d.sessions, id)
	d.mu.Unlock()
}

func (d *Discoverer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions)
}

// prune 回收终态超过保留时长的会话。
func (d *Discoverer) prune() {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for id, s := range d.sessions {
		s.mu.Lock()
		at := s.endedAt
		s.mu.Unlock()
		if !at.IsZero() && now.Sub(at) > keepResultFor {
			delete(d.sessions, id)
		}
	}
}

// connectDingTalkStream 用官方 SDK 建一条临时连接。
//
// 关掉自动重连是关键：SDK 在连接断开后默认会重连，临时监听结束后必须真正断开，
// 否则进程里会残留一条越连越多的长连接。
func connectDingTalkStream(ctx context.Context, appKey, appSecret string, onMessage func(*chatbot.BotCallbackDataModel)) (streamCloser, error) {
	cli := client.NewStreamClient(
		client.WithAppCredential(client.NewAppCredentialConfig(appKey, appSecret)),
		client.WithAutoReconnect(false),
	)
	cli.RegisterChatBotCallbackRouter(func(_ context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
		onMessage(data)
		return []byte(""), nil
	})

	done := make(chan error, 1)
	go func() {
		err := cli.Start(ctx)
		// 超时分支已经返回后，Start 仍可能在后台连上：这里补一次关闭，别留孤儿连接。
		if ctx.Err() != nil {
			cli.Close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			cli.Close()
			return nil, errors.New(streamErrText(err))
		}
		return cli, nil
	case <-time.After(discoverConnect):
		cli.Close()
		return nil, errors.New("连接钉钉消息通道超时，请检查网络")
	}
}

// streamErrText 把 SDK 的 HTTP 错误整理成人话。
//
// SDK 的 ErrorFromHttpResponseBody 把整个响应体当 error 返回，直接透给用户
// 就是一段 {"requestid":...,"code":"authFailed"}，抄不出重点。
func streamErrText(err error) string {
	raw := strings.TrimSpace(err.Error())
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if strings.HasPrefix(raw, "{") && json.Unmarshal([]byte(raw), &e) == nil && e.Code != "" {
		if strings.EqualFold(e.Code, "authFailed") {
			return "钉钉鉴权失败：AppKey / AppSecret 不正确，或应用还没开通机器人能力"
		}
		if e.Message != "" {
			return e.Code + "：" + e.Message
		}
		return e.Code
	}
	return raw
}
