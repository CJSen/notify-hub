package dingtalk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

// fakeStream 记录关闭状态，用来断言「拿到 ID 后连接真的关了」。
type fakeStream struct {
	mu     sync.Mutex
	closed bool
}

func (f *fakeStream) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *fakeStream) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// newFakeDiscoverer 造一个不连真 WebSocket 的 Discoverer，并把消息回调交给测试。
// 真实实现里回调来自 SDK 的协程，这里由测试直接推，行为等价。
func newFakeDiscoverer(t *testing.T) (*Discoverer, *fakeStream, func(*chatbot.BotCallbackDataModel)) {
	t.Helper()
	fs := &fakeStream{}
	var mu sync.Mutex
	var cb func(*chatbot.BotCallbackDataModel)

	d := NewDiscoverer()
	d.timeout = 5 * time.Second
	d.connect = func(_ context.Context, _, _ string, onMessage func(*chatbot.BotCallbackDataModel)) (streamCloser, error) {
		mu.Lock()
		cb = onMessage
		mu.Unlock()
		return fs, nil
	}

	push := func(m *chatbot.BotCallbackDataModel) {
		mu.Lock()
		f := cb
		mu.Unlock()
		if f == nil {
			t.Fatal("还没有拿到消息回调，Start 应先完成建连")
		}
		f(m)
	}
	return d, fs, push
}

// waitStatus 等到会话离开 waiting（或超时失败），测试里不用 sleep 猜时序。
func waitStatus(t *testing.T, d *Discoverer, id string) DiscoveryResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := d.Get(id)
		if err != nil {
			t.Fatalf("Get 失败: %v", err)
		}
		if res.Status != DiscoveryWaiting {
			return res
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("5s 内没有离开 waiting")
	return DiscoveryResult{}
}

func waitClosed(t *testing.T, fs *fakeStream) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fs.isClosed() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("拿到群 ID 后连接没有被关闭")
}

// 正常路径：群里 @ 一句，conversationId / 群名都要带回来，并且立刻断开连接。
func TestDiscoverGroupConversation(t *testing.T) {
	d, fs, push := newFakeDiscoverer(t)
	defer d.Close()

	st, err := d.Start("dingabc", "secret")
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if st.Expires <= 0 {
		t.Errorf("Expires = %d，应大于 0", st.Expires)
	}

	push(&chatbot.BotCallbackDataModel{
		ConversationId:    "cidABC==",
		ConversationType:  "2",
		ConversationTitle: "运维通知群",
		SenderNick:        "张三",
		SenderStaffId:     "manager4220",
	})

	res := waitStatus(t, d, st.ID)
	if res.Status != DiscoveryFound {
		t.Fatalf("状态 = %q（%s），期望 found", res.Status, res.Message)
	}
	if res.ConversationID != "cidABC==" {
		t.Errorf("conversation_id = %q", res.ConversationID)
	}
	if res.Title != "运维通知群" {
		t.Errorf("title = %q，群名要一起带回来供核对", res.Title)
	}
	if res.SenderID != "manager4220" {
		t.Errorf("sender_id = %q", res.SenderID)
	}
	waitClosed(t, fs)
}

// 单聊消息不能当群 ID 用：要继续等，并告诉用户方向错了。
func TestDiscoverIgnoresDirectMessage(t *testing.T) {
	d, _, push := newFakeDiscoverer(t)
	defer d.Close()

	st, err := d.Start("dingabc", "secret")
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	push(&chatbot.BotCallbackDataModel{ConversationId: "cidDM==", ConversationType: "1"})
	res, _ := d.Get(st.ID)
	if res.Status != DiscoveryWaiting {
		t.Fatalf("状态 = %q，单聊消息不该结束监听", res.Status)
	}
	if !strings.Contains(res.Hint, "单聊") {
		t.Errorf("hint = %q，期望提示收到的是单聊消息", res.Hint)
	}

	// 换成群消息后仍能正常结束。
	push(&chatbot.BotCallbackDataModel{ConversationId: "cidGROUP==", ConversationType: "2"})
	res = waitStatus(t, d, st.ID)
	if res.Status != DiscoveryFound || res.ConversationID != "cidGROUP==" {
		t.Fatalf("群消息后结果 = %+v，期望 found + cidGROUP==", res)
	}
}

// 一直没人 @ 就超时，文案要说清下一步怎么做。
func TestDiscoverTimeout(t *testing.T) {
	d, _, _ := newFakeDiscoverer(t)
	defer d.Close()
	d.timeout = 60 * time.Millisecond

	st, err := d.Start("dingabc", "secret")
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitStatus(t, d, st.ID)
	if res.Status != DiscoveryTimeout {
		t.Fatalf("状态 = %q，期望 timeout", res.Status)
	}
	if !strings.Contains(res.Message, "群") {
		t.Errorf("message = %q，期望提示去群里 @ 机器人", res.Message)
	}
}

// 关闭弹窗要能停掉监听，否则后台一直挂着一条连接。
func TestDiscoverCancel(t *testing.T) {
	d, fs, _ := newFakeDiscoverer(t)
	defer d.Close()

	st, err := d.Start("dingabc", "secret")
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if err := d.Cancel(st.ID); err != nil {
		t.Fatalf("Cancel 失败: %v", err)
	}
	res, _ := d.Get(st.ID)
	if res.Status != DiscoveryCanceled {
		t.Fatalf("状态 = %q，期望 canceled", res.Status)
	}
	waitClosed(t, fs)
	if _, err := d.Get("nope"); !errors.Is(err, ErrDiscoveryNotFound) {
		t.Errorf("Get(未知 id) = %v，期望 ErrDiscoveryNotFound", err)
	}
}

// 建连失败要当场报错，而不是先给前端一个「正在监听」再默默失败。
func TestDiscoverConnectError(t *testing.T) {
	d := NewDiscoverer()
	defer d.Close()
	d.connect = func(context.Context, string, string, func(*chatbot.BotCallbackDataModel)) (streamCloser, error) {
		return nil, errors.New("invalid client_id or client_secret")
	}

	if _, err := d.Start("dingabc", "wrong"); err == nil {
		t.Fatal("凭证错误时 Start 应返回错误")
	} else if !strings.Contains(err.Error(), "invalid") {
		t.Errorf("err = %v，期望带上上游原因", err)
	}
	if n := d.count(); n != 0 {
		t.Errorf("失败后残留 %d 个会话，应清理掉", n)
	}
}

// 同时监听的数量要有上限：每条监听都是一条 WebSocket。
func TestDiscoverMaxSessions(t *testing.T) {
	d, _, _ := newFakeDiscoverer(t)
	defer d.Close()

	for i := 0; i < maxDiscoverSessions; i++ {
		if _, err := d.Start("dingabc", "secret"); err != nil {
			t.Fatalf("第 %d 个 Start 失败: %v", i+1, err)
		}
	}
	if _, err := d.Start("dingabc", "secret"); err == nil {
		t.Fatalf("超过 %d 个后应拒绝", maxDiscoverSessions)
	}
}

// SDK 把整段响应体当错误文本，得整理成人话，否则前端会显示一大段 JSON。
func TestStreamErrText(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"requestid":"x","code":"authFailed","message":"鉴权失败"}`, "钉钉鉴权失败"},
		{`{"code":"Forbidden.AccessDenied","message":"无权限"}`, "Forbidden.AccessDenied：无权限"},
		{`dial tcp: i/o timeout`, "dial tcp: i/o timeout"},
	}
	for _, c := range cases {
		got := streamErrText(errors.New(c.in))
		if !strings.Contains(got, c.want) {
			t.Errorf("streamErrText(%q) = %q，期望包含 %q", c.in, got, c.want)
		}
	}
	if strings.Contains(streamErrText(errors.New(cases[0].in)), "requestid") {
		t.Error("鉴权失败不该把原始 JSON 透给用户")
	}
}
