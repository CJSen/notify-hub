package feishu_bot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// 锁住契约最容易写错的点：New 非空、Name 与 Metadata.Name 一致、
// 必须实现 SenderProvider，且通道类型缺省等于插件名。
func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "feishu_bot" {
		t.Fatalf("Name() = %q，期望 feishu_bot", got)
	}
	if got := p.Metadata().Name; got != p.Name() {
		t.Fatalf("Metadata().Name = %q 与 Name() = %q 不一致", got, p.Name())
	}
	if got := p.Metadata().DisplayName; got == "" {
		t.Fatal("DisplayName 为空，meta.json 的 display_name 未生效")
	}
	sp, ok := p.(contract.SenderProvider)
	if !ok || sp.Sender() == nil {
		t.Fatal("未实现 SenderProvider，插件不会出现在新增通道的类型下拉里")
	}
	if got := sp.Sender().Type(); got != p.Name() {
		t.Fatalf("Sender().Type() = %q，期望等于 name %q", got, p.Name())
	}
	if err := p.Init(context.Background()); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

func TestSecretFields(t *testing.T) {
	sf, ok := New(nil).(contract.SecretFieldsProvider)
	if !ok {
		t.Fatal("未实现 SecretFieldsProvider，app_secret 会被明文回填")
	}
	var hasSecret bool
	for _, k := range sf.SecretFields() {
		if k == "app_secret" {
			hasSecret = true
		}
		if k == "chat_id" || k == "email" {
			t.Errorf("%s 不是密钥，不应出现在 SecretFields", k)
		}
	}
	if !hasSecret {
		t.Errorf("SecretFields() = %v，缺少 app_secret", sf.SecretFields())
	}
}

func TestValidate(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{"app_id": "cli_abc", "app_secret": "s", "chat_id": "oc_123"}
	}
	cases := []struct {
		name string
		mod  func(map[string]string)
		want bool
	}{
		{"合法 chat_id", func(m map[string]string) {}, true},
		{"合法 email", func(m map[string]string) { delete(m, "chat_id"); m["email"] = "a@b.com" }, true},
		{"两者都缺", func(m map[string]string) { delete(m, "chat_id") }, false},
		{"app_id 前缀错", func(m map[string]string) { m["app_id"] = "abc" }, false},
		{"缺 secret", func(m map[string]string) { delete(m, "app_secret") }, false},
		{"chat_id 前缀错", func(m map[string]string) { m["chat_id"] = "123" }, false},
		{"email 缺 @", func(m map[string]string) { delete(m, "chat_id"); m["email"] = "abc" }, false},
	}
	s := newSender(nil, "feishu_bot")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := base()
			c.mod(cfg)
			err := s.Validate(cfg)
			if got := err == nil; got != c.want {
				t.Errorf("Validate(%v) err=%v，期望通过=%v", cfg, err, c.want)
			}
		})
	}
}

// receive_id_type 由 target_id 形态推出：群聊必是 chat_id，单聊看是 open_id 还是邮箱。
func TestReceiver(t *testing.T) {
	cases := []struct {
		name string
		c    Config
		id   string
		typ  string
	}{
		{"群聊", Config{TargetType: TargetGroup, TargetID: "oc_1"}, "oc_1", "chat_id"},
		{"单聊 open_id", Config{TargetType: TargetP2P, TargetID: "ou_1"}, "ou_1", "open_id"},
		{"单聊邮箱", Config{TargetType: TargetP2P, TargetID: "a@b.com"}, "a@b.com", "email"},
		{"空目标", Config{}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id, typ := Receiver(c.c)
			if id != c.id || typ != c.typ {
				t.Errorf("Receiver(%+v) = %q/%q，期望 %q/%q", c.c, id, typ, c.id, c.typ)
			}
		})
	}
}

// 0.2.x 存的是 chat_id / email 两个独立字段，升级后老通道必须还能发出去：
// 缺 target_id 时按来源回退，并据此修正 target_type（否则会被默认值判成单聊）。
func TestParseConfigLegacy(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]string
		want Config
	}{
		{
			"老群聊字段",
			map[string]string{"app_id": "cli_a", "app_secret": "s", "chat_id": "oc_1"},
			Config{AppID: "cli_a", AppSecret: "s", TargetType: TargetGroup, TargetID: "oc_1"},
		},
		{
			"老邮箱字段",
			map[string]string{"app_id": "cli_a", "app_secret": "s", "email": "a@b.com"},
			Config{AppID: "cli_a", AppSecret: "s", TargetType: TargetP2P, TargetID: "a@b.com"},
		},
		{
			"新字段优先于老字段",
			map[string]string{"app_id": "cli_a", "app_secret": "s", "target_type": "p2p", "target_id": "ou_1", "chat_id": "oc_1"},
			Config{AppID: "cli_a", AppSecret: "s", TargetType: TargetP2P, TargetID: "ou_1"},
		},
		{
			"target_type 非法回落单聊",
			map[string]string{"app_id": "cli_a", "app_secret": "s", "target_type": "wat", "target_id": "ou_1"},
			Config{AppID: "cli_a", AppSecret: "s", TargetType: TargetP2P, TargetID: "ou_1"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ParseConfig(c.cfg); got != c.want {
				t.Errorf("ParseConfig = %+v，期望 %+v", got, c.want)
			}
		})
	}
}

// feishuServer 起一个假的开放平台：token 端点 + 消息端点 + 群列表端点。
type feishuServer struct {
	*httptest.Server
	tokenCalls int32
	msgCalls   int32
	// lastBody 最近一次发消息的请求体；lastQuery 是查询串。
	lastBody  map[string]any
	lastQuery string
	// msgStatus 是连续第几次发消息开始返回 msgCode（0 表示一直成功）。
	msgCode int
	// botCode 非 0 时 bot/v3/info 返回该错误码（模拟未开通机器人能力）。
	botCode  int
	chatList func(n int) []chatItem
	chatN    int32
	// scopeIDs 是 contact/v3/scopes 返回的可发用户 open_id。
	scopeIDs []string
	// userNames 是 batch 接口补的名字；为 nil 时模拟「缺姓名权限」（name 全空）。
	userNames map[string]string
	// scopeCode 非 0 时 scopes 返回该错误码（模拟缺 contact 权限）。
	scopeCode int
}

func newFeishuServer(t *testing.T) *feishuServer {
	t.Helper()
	fs := &feishuServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fs.tokenCalls, 1)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-test","expire":7200}`))
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&fs.msgCalls, 1)
		fs.lastQuery = r.URL.Query().Encode()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fs.lastBody = body
		if r.Header.Get("Authorization") != "Bearer t-test" {
			t.Errorf("Authorization = %q，期望 Bearer t-test", r.Header.Get("Authorization"))
		}
		if fs.msgCode != 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": fs.msgCode, "msg": "boom"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{"message_id": "om_" + string(rune('0'+n))},
		})
	})
	mux.HandleFunc("/open-apis/im/v1/chats", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&fs.chatN, 1)
		items := fs.chatList(int(n))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{"items": items, "has_more": false},
		})
	})
	mux.HandleFunc("/open-apis/contact/v3/scopes", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t-test" {
			t.Errorf("scopes Authorization = %q", r.Header.Get("Authorization"))
		}
		if fs.scopeCode != 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": fs.scopeCode, "msg": "Access denied. One of the following scopes is required: [contact:scope:readonly]"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{"user_ids": fs.scopeIDs, "has_more": false},
		})
	})
	// batch 接口按「调用方给了哪些 user_ids」回填，用重复 key 传参。
	mux.HandleFunc("/open-apis/contact/v3/users/batch", func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["user_ids"]
		items := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			name := ""
			if fs.userNames != nil {
				name = fs.userNames[id] // 缺权限时飞书就是给 null，这里用空串等价表达
			}
			items = append(items, map[string]any{"open_id": id, "name": name, "is_agent": false})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok", "data": map[string]any{"items": items},
		})
	})
	mux.HandleFunc("/open-apis/bot/v3/info", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t-test" {
			t.Errorf("bot info Authorization = %q", r.Header.Get("Authorization"))
		}
		if fs.botCode != 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": fs.botCode, "msg": "denied"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"bot": map[string]any{"app_name": "notify-hub", "open_id": "ou_bot"},
		})
	})
	fs.Server = httptest.NewServer(mux)
	t.Cleanup(fs.Close)
	return fs
}

func (fs *feishuServer) sender() *Sender {
	s := newSender(&contract.Env{HTTP: fs.Client()}, "feishu_bot")
	s.api.base = fs.URL
	return s
}

func TestSend(t *testing.T) {
	fs := newFeishuServer(t)
	s := fs.sender()

	res, err := s.Send(context.Background(), map[string]string{
		"app_id": "cli_abc", "app_secret": "sec", "chat_id": "oc_1",
	}, adapter.Message{Title: "标题", Content: "正文", Link: "https://example.com"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "om_1" {
		t.Errorf("message_id = %q，期望 om_1", res.PlatformMsgID)
	}
	if !strings.Contains(fs.lastQuery, "receive_id_type=chat_id") {
		t.Errorf("query = %q，期望 receive_id_type=chat_id", fs.lastQuery)
	}
	if fs.lastBody["receive_id"] != "oc_1" {
		t.Errorf("receive_id = %v", fs.lastBody["receive_id"])
	}
	if fs.lastBody["msg_type"] != "text" {
		t.Errorf("msg_type = %v", fs.lastBody["msg_type"])
	}
	// content 必须是 JSON 字符串，不是对象——这是该接口最容易写错的地方。
	content, ok := fs.lastBody["content"].(string)
	if !ok {
		t.Fatalf("content 是 %T，期望 string", fs.lastBody["content"])
	}
	var inner map[string]string
	if err := json.Unmarshal([]byte(content), &inner); err != nil {
		t.Fatalf("content 不是合法 JSON: %v", err)
	}
	if !strings.Contains(inner["text"], "标题") || !strings.Contains(inner["text"], "正文") {
		t.Errorf("text = %q，标题或正文丢失", inner["text"])
	}
	if got := atomic.LoadInt32(&fs.tokenCalls); got != 1 {
		t.Errorf("token 请求 %d 次，期望 1 次（应命中缓存）", got)
	}
}

func TestSendEmail(t *testing.T) {
	fs := newFeishuServer(t)
	s := fs.sender()
	if _, err := s.Send(context.Background(), map[string]string{
		"app_id": "cli_abc", "app_secret": "sec", "email": "a@b.com",
	}, adapter.Message{Content: "x"}); err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if !strings.Contains(fs.lastQuery, "receive_id_type=email") {
		t.Errorf("query = %q，期望 receive_id_type=email", fs.lastQuery)
	}
	if fs.lastBody["receive_id"] != "a@b.com" {
		t.Errorf("receive_id = %v", fs.lastBody["receive_id"])
	}
}

// token 被服务端判失效时应丢弃缓存并重试一次，而不是直接把失败抛给调用方。
func TestSendTokenRefresh(t *testing.T) {
	fs := newFeishuServer(t)
	fs.msgCode = codeTokenInvalid
	s := fs.sender()

	_, err := s.Send(context.Background(), map[string]string{
		"app_id": "cli_abc", "app_secret": "sec", "chat_id": "oc_1",
	}, adapter.Message{Content: "x"})
	if !errors.Is(err, adapter.ErrConfig) {
		t.Fatalf("err = %v，期望归为 ErrConfig（重试后仍失效）", err)
	}
	if got := atomic.LoadInt32(&fs.msgCalls); got != 2 {
		t.Errorf("发消息 %d 次，期望 2 次（失效后重试一次）", got)
	}
	if got := atomic.LoadInt32(&fs.tokenCalls); got != 2 {
		t.Errorf("token 请求 %d 次，期望 2 次（失效后重新换）", got)
	}
}

func TestSendErrorClassify(t *testing.T) {
	cases := []struct {
		code int
		want error
	}{
		{codeRateLimited, adapter.ErrRetryable},
		{codeBotNotInChat, adapter.ErrConfig},
		{codeNoPermission, adapter.ErrConfig},
		{codeBotDisabled, adapter.ErrConfig},
		{99999, adapter.ErrInvalid},
	}
	for _, c := range cases {
		fs := newFeishuServer(t)
		fs.msgCode = c.code
		s := fs.sender()
		_, err := s.Send(context.Background(), map[string]string{
			"app_id": "cli_abc", "app_secret": "sec", "chat_id": "oc_1",
		}, adapter.Message{Content: "x"})
		if !errors.Is(err, c.want) {
			t.Errorf("code=%d 分类 = %v，期望 %v", c.code, err, c.want)
		}
	}
}

// 群列表：机器人已在多少群就返回多少群，顺序与上游一致。
// 这条替代了旧的「差集发现」——差集永远看不到机器人本来就在的群。
func TestListChatsAll(t *testing.T) {
	fs := newFeishuServer(t)
	fs.chatList = func(int) []chatItem {
		return []chatItem{
			{ChatID: "oc_1", Name: "研发群"},
			{ChatID: "oc_2", Name: "运营群", External: true},
		}
	}
	c := newAPIClient(fs.Client())
	c.base = fs.URL

	chats, err := c.ListChats(context.Background(), "t-test")
	if err != nil {
		t.Fatalf("ListChats 失败: %v", err)
	}
	if len(chats) != 2 {
		t.Fatalf("拿到 %d 个群，期望 2 个（全量列举，不是差集）", len(chats))
	}
	if chats[0].ChatID != "oc_1" || chats[0].Name != "研发群" {
		t.Errorf("第一项 = %+v，期望 oc_1/研发群", chats[0])
	}
	if !chats[1].External {
		t.Error("外部群标记丢了，前端没法区分内外")
	}
}

// 缺 im:chat:readonly 时 ListChats 必须带回可判定的错误码，
// /chats 才能把它翻成「去开通权限」而不是一句 500。
func TestListChatsNoPermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t","expire":7200}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":99991672,"msg":"Access denied. One of the following scopes is required: [im:chat:readonly]"}`))
	}))
	defer srv.Close()

	c := newAPIClient(srv.Client())
	c.base = srv.URL
	_, err := c.ListChats(context.Background(), "t")
	ae := asAPIError(err)
	if ae == nil || ae.Code != codeNoPermission {
		t.Fatalf("err = %v，期望 codeNoPermission", err)
	}
	if msg := verifyMessage(err); !strings.Contains(msg, "im:chat:readonly") {
		t.Errorf("文案 = %q，应提示去开通权限", msg)
	}
}

// 国际版必须换成 larksuite 域名，否则手机端打不开这个 applink。
func TestBotApplink(t *testing.T) {
	if got := botApplink("https://open.feishu.cn", "cli_a"); !strings.HasPrefix(got, "https://applink.feishu.cn/client/bot/open?appId=cli_a") {
		t.Errorf("国内版 applink = %q", got)
	}
	if got := botApplink("https://open.larksuite.com", "cli_a"); !strings.HasPrefix(got, "https://applink.larksuite.com/") {
		t.Errorf("国际版 applink = %q，期望 larksuite 域名", got)
	}
}

// 同一消息发往同一目标必须得到同一个 uuid：
// 引擎重试、进程恢复都会重发同一条消息，靠它让飞书只成功一次。
func TestSendIdempotencyKey(t *testing.T) {
	fs := newFeishuServer(t)
	s := fs.sender()
	cfg := map[string]string{"app_id": "cli_abc", "app_secret": "sec", "chat_id": "oc_1"}

	send := func(id string) string {
		t.Helper()
		if _, err := s.Send(context.Background(), cfg, adapter.Message{ID: id, Content: "x"}); err != nil {
			t.Fatalf("Send 失败: %v", err)
		}
		key, _ := fs.lastBody["uuid"].(string)
		return key
	}

	first := send("msg-1")
	again := send("msg-1")
	if first == "" {
		t.Fatal("有消息 ID 时应携带 uuid")
	}
	if first != again {
		t.Errorf("同一消息的 uuid 不一致：%q vs %q", first, again)
	}
	if len(first) > 50 {
		t.Errorf("uuid 长度 %d 超过飞书上限 50", len(first))
	}
	if other := send("msg-2"); other == first {
		t.Error("不同消息不应共用 uuid（否则第二条会被去重掉）")
	}
	if len(send("")) != 0 {
		t.Error("消息 ID 为空时不应携带 uuid（通道自测需要能重复发）")
	}
}

// 机器人档案用于确认「填的是哪个应用」，取不到时不能影响凭证校验。
func TestBotInfo(t *testing.T) {
	fs := newFeishuServer(t)
	api := newAPIClient(fs.Client())
	api.base = fs.URL

	bot, err := api.BotInfo(context.Background(), "t-test")
	if err != nil {
		t.Fatalf("BotInfo 失败: %v", err)
	}
	if bot.AppName != "notify-hub" || bot.OpenID != "ou_bot" {
		t.Errorf("bot = %+v，期望 notify-hub/ou_bot", bot)
	}

	fs.botCode = 232025
	if _, err := api.BotInfo(context.Background(), "t-test"); err == nil {
		t.Fatal("上游报错时 BotInfo 应返回错误")
	}
}

// ---- 扫码创建应用（device flow）----

// newRegistrar 起一个假的账号域，handler 按 action 与「第几次 poll」决定响应。
func newRegistrar(t *testing.T, h func(action string, poll int32) map[string]any) *Registrar {
	t.Helper()
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		action := r.PostFormValue("action")
		if action == "" {
			t.Errorf("请求未携带 action，form=%v", r.PostForm)
		}
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q，期望表单编码", r.Header.Get("Content-Type"))
		}
		n := atomic.LoadInt32(&polls)
		if action == "poll" {
			atomic.AddInt32(&polls, 1)
		}
		_ = json.NewEncoder(w).Encode(h(action, n))
	}))
	t.Cleanup(srv.Close)

	r := NewRegistrar(srv.Client(), srv.URL)
	r.accountsBase = srv.URL
	r.interval = 5 * time.Millisecond
	r.timeout = 10 * time.Second
	return r
}

// waitReg 等到会话离开 running，返回最终快照。
func waitReg(t *testing.T, r *Registrar, id string) regResult {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		res, err := r.Get(id)
		if err != nil {
			t.Fatalf("Get 失败: %v", err)
		}
		if res.Status != StatusRunning {
			return res
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("2s 内没有离开 running 状态")
	return regResult{}
}

// 正常路径：pending 一次后成功，三个字段都要带回来（open_id 是单聊能直发的关键）。
func TestRegisterFound(t *testing.T) {
	r := newRegistrar(t, func(action string, poll int32) map[string]any {
		switch action {
		case "init":
			return map[string]any{"supported_auth_methods": []string{"client_secret"}}
		case "begin":
			return map[string]any{
				"device_code":               "dc-1",
				"user_code":                 "ABCD-1234",
				"verification_uri_complete": "https://open.feishu.cn/page/launcher?user_code=ABCD-1234",
				"expires_in":                float64(3600),
				"interval":                  float64(1),
			}
		}
		if poll == 0 {
			return map[string]any{"error": "authorization_pending"}
		}
		return map[string]any{
			"client_id":     "cli_scanned",
			"client_secret": "sec-scanned",
			"user_info":     map[string]any{"open_id": "ou_scan", "tenant_brand": "feishu"},
		}
	})
	defer r.Close()

	id, qrURL, qrPNG, interval, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if !strings.Contains(qrURL, "user_code=ABCD-1234") {
		t.Errorf("二维码内容 = %q，期望携带 user_code", qrURL)
	}
	if !strings.HasPrefix(qrPNG, "data:image/png;base64,") {
		t.Error("二维码不是 PNG data URL")
	}
	if interval != "1" {
		t.Errorf("interval = %q，期望沿用 begin 返回的 1", interval)
	}

	res := waitReg(t, r, id)
	if res.Status != StatusFound {
		t.Fatalf("状态 = %q（%s），期望 found", res.Status, res.Message)
	}
	if res.AppID != "cli_scanned" || res.AppSecret != "sec-scanned" {
		t.Errorf("凭证 = %q/%q，回填会失败", res.AppID, res.AppSecret)
	}
	if res.OpenID != "ou_scan" {
		t.Errorf("open_id = %q，拿不到就无法零配置单聊", res.OpenID)
	}
}

// 用户在飞书端点了取消：应当立刻停在 error，不要空转到超时。
func TestRegisterDenied(t *testing.T) {
	r := newRegistrar(t, func(action string, _ int32) map[string]any {
		if action == "begin" {
			return map[string]any{
				"device_code": "dc-2", "verification_uri_complete": "https://x/y", "interval": float64(1),
			}
		}
		return map[string]any{"error": "access_denied", "error_description": "user denied"}
	})
	defer r.Close()

	id, _, _, _, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, id)
	if res.Status != StatusError {
		t.Fatalf("状态 = %q，期望 error", res.Status)
	}
	if !strings.Contains(res.Message, "取消") {
		t.Errorf("message = %q，期望提示已取消", res.Message)
	}
}

// device_code 过期要归为 timeout 并给可照做的文案。
func TestRegisterExpired(t *testing.T) {
	r := newRegistrar(t, func(action string, _ int32) map[string]any {
		if action == "begin" {
			return map[string]any{
				"device_code": "dc-3", "verification_uri_complete": "https://x/y", "interval": float64(1),
			}
		}
		return map[string]any{"error": "expired_token"}
	})
	defer r.Close()

	id, _, _, _, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, id)
	if res.Status != StatusTimeout {
		t.Fatalf("状态 = %q，期望 timeout", res.Status)
	}
}

// begin 阶段就被拒（例如 request_user_info 写成白名单外的值）：
// Start 必须直接报错，而不是发一张扫了也没用的二维码。
func TestRegisterBeginRejected(t *testing.T) {
	r := newRegistrar(t, func(action string, _ int32) map[string]any {
		if action == "begin" {
			return map[string]any{
				"error":             "invalid_request",
				"error_description": "The app registration request user info is unsupported.",
			}
		}
		return map[string]any{}
	})
	defer r.Close()

	_, _, _, _, err := r.Start(context.Background())
	if err == nil {
		t.Fatal("begin 被拒时 Start 应返回错误")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("err = %v，期望带上飞书的原始说明", err)
	}
}

// 关闭弹窗必须能真的停掉后台轮询，否则会白跑到超时。
func TestRegisterCancel(t *testing.T) {
	r := newRegistrar(t, func(action string, _ int32) map[string]any {
		if action == "begin" {
			return map[string]any{
				"device_code": "dc-4", "verification_uri_complete": "https://x/y", "interval": float64(1),
			}
		}
		return map[string]any{"error": "authorization_pending"}
	})
	defer r.Close()

	id, _, _, _, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if err := r.Cancel(id); err != nil {
		t.Fatalf("Cancel 失败: %v", err)
	}
	res := waitReg(t, r, id)
	if res.Status != StatusCanceled {
		t.Fatalf("状态 = %q，期望 canceled", res.Status)
	}
	if _, err := r.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get 不存在的会话 err = %v，期望 ErrNotFound", err)
	}
}

// ---- 单聊：列出应用可发给的人 ----

// 正常路径：scopes 给 open_id，batch 补姓名，两部分要合起来。
func TestListUsersFromScopes(t *testing.T) {
	fs := newFeishuServer(t)
	fs.scopeIDs = []string{"ou_a", "ou_b"}
	fs.userNames = map[string]string{"ou_a": "张三", "ou_b": "李四"}

	c := newAPIClient(fs.Client())
	c.base = fs.URL
	users, err := c.ListUsers(context.Background(), "t-test")
	if err != nil {
		t.Fatalf("ListUsers 失败: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("拿到 %d 个人，期望 2 个", len(users))
	}
	if users[0].OpenID != "ou_a" || users[0].Name != "张三" {
		t.Errorf("第一项 = %+v，期望 ou_a/张三", users[0])
	}
}

// 缺 contact:user.base:readonly 时飞书对 batch 返回 code=0 但 name 为 null。
// 这不能让整次列举失败——open_id 本身就已经够用来发消息了。
func TestListUsersWithoutNames(t *testing.T) {
	fs := newFeishuServer(t)
	fs.scopeIDs = []string{"ou_only"}
	fs.userNames = nil // 姓名全是空

	c := newAPIClient(fs.Client())
	c.base = fs.URL
	users, err := c.ListUsers(context.Background(), "t-test")
	if err != nil {
		t.Fatalf("缺姓名权限不应报错，实际: %v", err)
	}
	if len(users) != 1 || users[0].OpenID != "ou_only" {
		t.Fatalf("users = %+v，期望仍有 ou_only", users)
	}
	if users[0].Name != "" {
		t.Errorf("name = %q，缺权限时应为空（前端据此显示占位）", users[0].Name)
	}
}

// 范围为空是合法状态（应用没人可用），必须返回空列表而不是错误，
// 否则前端会把「没人」误报成「接口坏了」。
func TestListUsersEmptyScope(t *testing.T) {
	fs := newFeishuServer(t)
	fs.scopeIDs = nil

	c := newAPIClient(fs.Client())
	c.base = fs.URL
	users, err := c.ListUsers(context.Background(), "t-test")
	if err != nil {
		t.Fatalf("空范围不应报错: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("users = %+v，期望为空", users)
	}
}

// 真正缺权限（没有 contact:scope:readonly）时要带回可判定的错误码。
func TestListUsersNoPermission(t *testing.T) {
	fs := newFeishuServer(t)
	fs.scopeCode = codeNoPermission

	c := newAPIClient(fs.Client())
	c.base = fs.URL
	_, err := c.ListUsers(context.Background(), "t-test")
	ae := asAPIError(err)
	if ae == nil || ae.Code != codeNoPermission {
		t.Fatalf("err = %v，期望 codeNoPermission", err)
	}
	if msg := verifyMessage(err); !strings.Contains(msg, "contact:scope:readonly") {
		t.Errorf("文案 = %q，应提示去开通指定权限", msg)
	}
}
