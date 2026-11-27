package qq

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

// fakeGateway 起一个本地 WS 服务替代 botgo 的网关地址。
func fakeGateway(t *testing.T, handle func(conn *websocket.Conn)) (*Discoverer, *int) {
	t.Helper()
	var conns int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conns++
		handle(conn)
	}))
	t.Cleanup(srv.Close)

	m := NewDiscoverer()
	m.gateway = func(context.Context, string, string) (string, string, error) {
		return "ws" + strings.TrimPrefix(srv.URL, "http"), "tok-1", nil
	}
	return m, &conns
}

func hello(conn *websocket.Conn, intervalMS int) {
	_ = conn.WriteJSON(map[string]any{
		"op": opHello, "d": map[string]any{"heartbeat_interval": intervalMS},
	})
}

func readIdentify(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return nil
	}
	var p struct {
		Op int            `json:"op"`
		D  map[string]any `json:"d"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	if p.Op != opIdentify {
		return map[string]any{"op": p.Op}
	}
	p.D["op"] = float64(p.Op)
	return p.D
}

func waitStatus(t *testing.T, m *Discoverer, id string, want ...string) (status, openid, typ string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, oid, tt, _ := m.Get(id)
		for _, w := range want {
			if st == w {
				return st, oid, tt
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, oid, _, _ := m.Get(id)
	t.Fatalf("等待 %v 超时，当前 status=%q openid=%q", want, st, oid)
	return "", "", ""
}

func TestDiscoverGroupOpenid(t *testing.T) {
	identifyCh := make(chan map[string]any, 1)
	m, conns := fakeGateway(t, func(conn *websocket.Conn) {
		hello(conn, 60000)
		identifyCh <- readIdentify(t, conn)
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch, "t": "GROUP_AT_MESSAGE_CREATE", "s": 1,
			"d": map[string]any{"content": "hi", "group_openid": "GRP-OPENID"},
		})
		time.Sleep(300 * time.Millisecond)
	})

	id, err := m.Start(context.Background(), "app-1", "sec-1", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	st, openid, typ := waitStatus(t, m, id, StatusFound)
	if openid != "GRP-OPENID" || typ != "group" {
		t.Fatalf("status=%q openid=%q type=%q", st, openid, typ)
	}

	select {
	case d := <-identifyCh:
		if d == nil {
			t.Fatal("没有收到 op2 Identify")
		}
		if d["op"] != float64(opIdentify) {
			t.Fatalf("首个 payload 不是 Identify: %v", d)
		}
		if tok, _ := d["token"].(string); tok != "QQBot tok-1" {
			t.Fatalf("token = %v", d["token"])
		}
		if intents, _ := d["intents"].(float64); int(intents) != intentGroupAndC2C {
			t.Fatalf("intents = %v", d["intents"])
		}
		if shard, _ := d["shard"].([]any); len(shard) != 2 {
			t.Fatalf("shard = %v", d["shard"])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Identify 超时")
	}
	if *conns != 1 {
		t.Fatalf("连接数 = %d", *conns)
	}
}

func TestDiscoverC2CAndIgnoreOtherType(t *testing.T) {
	m, _ := fakeGateway(t, func(conn *websocket.Conn) {
		hello(conn, 60000)
		readIdentify(t, conn)
		// 先发群消息：目标类型是 c2c，应被忽略
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch, "t": "GROUP_AT_MESSAGE_CREATE",
			"d": map[string]any{"group_openid": "GRP"},
		})
		time.Sleep(50 * time.Millisecond)
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch, "t": "C2C_MESSAGE_CREATE",
			"d": map[string]any{"content": "hi", "author": map[string]any{"user_openid": "USER-OPENID"}},
		})
		time.Sleep(300 * time.Millisecond)
	})

	id, err := m.Start(context.Background(), "app-2", "sec-2", "c2c", "ch-1")
	if err != nil {
		t.Fatal(err)
	}
	_, openid, typ := waitStatus(t, m, id, StatusFound)
	if openid != "USER-OPENID" || typ != "c2c" {
		t.Fatalf("openid=%q type=%q", openid, typ)
	}
}

// TestHeartbeat 校验收到 op10 后按间隔发 op1 心跳。
func TestHeartbeat(t *testing.T) {
	hb := make(chan struct{}, 4)
	m, _ := fakeGateway(t, func(conn *websocket.Conn) {
		hello(conn, 50)
		_ = conn.WriteJSON(map[string]any{"op": opHeartbeatAck})
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var p struct {
				Op int `json:"op"`
			}
			_ = json.Unmarshal(raw, &p)
			if p.Op == opHeartbeat {
				hb <- struct{}{}
				_ = conn.WriteJSON(map[string]any{"op": opHeartbeatAck})
			}
		}
	})

	id, err := m.Start(context.Background(), "app-3", "sec-3", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-hb:
	case <-time.After(3 * time.Second):
		t.Fatal("未收到心跳")
	}
	if err := m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	st, _, _, err := m.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if st != StatusCanceled {
		t.Fatalf("status = %q", st)
	}
}

func TestDiscoverBusyAndRestart(t *testing.T) {
	block := make(chan struct{})
	m, _ := fakeGateway(t, func(conn *websocket.Conn) {
		<-block // 一直不握手，保持 running
	})

	id, err := m.Start(context.Background(), "app-4", "sec-4", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), "app-4", "sec-4", "group", ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if err := m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	close(block)

	// 取消后应能重新启动
	if _, err := m.Start(context.Background(), "app-4", "sec-4", "group", ""); err != nil {
		t.Fatalf("重启失败: %v", err)
	}
}

func TestDiscoverTimeout(t *testing.T) {
	block := make(chan struct{})
	m, _ := fakeGateway(t, func(conn *websocket.Conn) {
		<-block
	})
	m.SetTimeout(150 * time.Millisecond)

	id, err := m.Start(context.Background(), "app-5", "sec-5", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	st, openid, _, err := m.Get(id)
	if err != nil || openid != "" {
		t.Fatalf("running 时不应有 openid: %q %v", openid, err)
	}
	if st != StatusRunning {
		t.Fatalf("status = %q", st)
	}
	waitStatus(t, m, id, StatusTimeout)
	close(block)
}

// TestSilentGatewayNoPanic 回归：网关发 hello 后长期静默（不回 ACK、不发数据）。
// 旧实现靠"读超时后 continue 重读"驱动心跳，gorilla 会把超时错误永久缓存并重放，
// 忙循环到 1000 次触发 panic；新实现心跳走独立写协程，读循环遇错即退，不会 panic。
func TestSilentGatewayNoPanic(t *testing.T) {
	m, _ := fakeGateway(t, func(conn *websocket.Conn) {
		hello(conn, 5) // 5ms 心跳：让读超时/心跳在测试窗口内反复发生
		readIdentify(t, conn)
		time.Sleep(400 * time.Millisecond) // 之后全程静默
	})
	m.SetTimeout(120 * time.Millisecond)

	id, err := m.Start(context.Background(), "app-silent", "sec-silent", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, id, StatusTimeout)
}

func TestStartValidation(t *testing.T) {
	m := NewDiscoverer()
	if _, err := m.Start(context.Background(), "", "s", "group", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("缺 app_id 应报 ErrInvalid, got %v", err)
	}
	if _, err := m.Start(context.Background(), "a", "", "group", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("缺 secret 应报 ErrInvalid, got %v", err)
	}
	if _, err := m.Start(context.Background(), "a", "s", "channel", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("非法 target_type 应报 ErrInvalid, got %v", err)
	}
	if _, _, _, err := m.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := m.Cancel("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestMatchEvent(t *testing.T) {
	group := payload{Type: "GROUP_AT_MESSAGE_CREATE", Data: json.RawMessage(`{"group_openid":"G"}`)}
	if openid, typ, ok := matchEvent(group); !ok || openid != "G" || typ != "group" {
		t.Fatalf("group: %q %q %v", openid, typ, ok)
	}
	c2c := payload{Type: "C2C_MESSAGE_CREATE", Data: json.RawMessage(`{"author":{"user_openid":"U"}}`)}
	if openid, typ, ok := matchEvent(c2c); !ok || openid != "U" || typ != "c2c" {
		t.Fatalf("c2c: %q %q %v", openid, typ, ok)
	}
	if _, _, ok := matchEvent(payload{Type: "AT_MESSAGE_CREATE", Data: json.RawMessage(`{}`)}); ok {
		t.Fatal("频道 @ 事件不应命中")
	}
}
