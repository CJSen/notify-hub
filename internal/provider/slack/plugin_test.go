package slack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// 测试用 token：形态合法（xox 前缀 + 足够长）即可，真实有效性由 auth.test 决定。
const testToken = "xoxb-1234567890-0987654321-AbCdEfGhIjKlMnOpQrStUvWx"

func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "slack" {
		t.Fatalf("Name() = %q，期望 slack（应来自 meta.json）", got)
	}
	if got := p.Metadata().Name; got != p.Name() {
		t.Fatalf("Metadata().Name = %q 与 Name() = %q 不一致", got, p.Name())
	}
	sp, ok := p.(contract.SenderProvider)
	if !ok || sp.Sender() == nil {
		t.Fatal("未实现 SenderProvider，插件不会出现在新增通道的类型下拉里")
	}
	if got := sp.Sender().Type(); got != "slack_bot" {
		t.Fatalf("Sender().Type() = %q，期望 slack_bot（来自 meta.json 的 channel_type）", got)
	}
	if _, ok := p.(contract.AdminProvider); !ok {
		t.Fatal("未实现 AdminProvider，主控「新增通道」里看不到本插件")
	}
	if err := p.Init(context.Background()); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

// 密钥声明必须存在；webhook_url 属于「凭证型地址」，不能列进来，
// 否则它会被当成「留空即不修改」的密钥，管理员再也改不了地址。
func TestSecretFields(t *testing.T) {
	sf, ok := New(nil).(contract.SecretFieldsProvider)
	if !ok {
		t.Fatal("未实现 SecretFieldsProvider，密钥字段会被明文回填")
	}
	keys := sf.SecretFields()
	if len(keys) != 1 || keys[0] != "bot_token" {
		t.Fatalf("SecretFields() = %v，期望 [bot_token]", keys)
	}
}

// send_mode 缺省时按填了哪个凭据推断，存量数据不会因为少一个字段就无法发送。
func TestParseConfigModeInfer(t *testing.T) {
	cases := []struct {
		cfg  map[string]string
		want string
	}{
		{map[string]string{"bot_token": testToken}, ModeBot},
		{map[string]string{"webhook_url": "https://hooks.slack.com/services/T/B/x"}, ModeWebhook},
		{map[string]string{"send_mode": "webhook", "bot_token": testToken}, ModeWebhook},
		{map[string]string{}, ModeBot},
	}
	for _, c := range cases {
		if got := ParseConfig(c.cfg).Mode; got != c.want {
			t.Errorf("ParseConfig(%v).Mode = %q，期望 %q", c.cfg, got, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]string
		want bool
	}{
		{"Bot 完整", map[string]string{"send_mode": "bot", "bot_token": testToken, "channel": "C0123ABCD"}, true},
		{"Bot 频道名", map[string]string{"bot_token": testToken, "channel": "#general"}, true},
		{"Bot 缺 token", map[string]string{"send_mode": "bot", "channel": "C0123ABCD"}, false},
		{"Bot token 前缀错", map[string]string{"send_mode": "bot", "bot_token": "sk-abcdefghijklmnopqrstu", "channel": "C0123ABCD"}, false},
		{"Bot 缺频道", map[string]string{"send_mode": "bot", "bot_token": testToken}, false},
		{"Bot 频道含空格", map[string]string{"send_mode": "bot", "bot_token": testToken, "channel": "general chat"}, false},
		{"Bot 用户 ID 私聊", map[string]string{"send_mode": "bot", "bot_token": testToken, "channel": "U0123ABCD"}, true},
		{"Bot @用户名不支持", map[string]string{"send_mode": "bot", "bot_token": testToken, "channel": "@alice"}, false},
		{"Webhook 完整", map[string]string{"send_mode": "webhook", "webhook_url": "https://hooks.slack.com/services/T/B/x"}, true},
		{"Webhook 缺地址", map[string]string{"send_mode": "webhook"}, false},
		{"Webhook 协议错", map[string]string{"send_mode": "webhook", "webhook_url": "hooks.slack.com/services/T/B/x"}, false},
		{"非法方式", map[string]string{"send_mode": "smtp"}, false},
	}
	s := newSender(nil, "slack_bot")
	for _, c := range cases {
		if got := s.Validate(c.cfg) == nil; got != c.want {
			t.Errorf("%s: Validate(%v) 通过=%v，期望 %v", c.name, c.cfg, got, c.want)
		}
	}
}

// Bot 模式：验证鉴权头、报文与 ts 解析。
func TestSendBot(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"channel":"C0123ABCD","ts":"1712345678.000100"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	res, err := s.Send(context.Background(), map[string]string{
		"send_mode": "bot", "bot_token": testToken, "channel": "C0123ABCD",
	}, adapter.Message{Title: "标题", Content: "正文", Link: "https://example.com"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "1712345678.000100" {
		t.Errorf("PlatformMsgID = %q，期望 ts", res.PlatformMsgID)
	}
	if gotPath != "/chat.postMessage" {
		t.Errorf("请求路径 = %q", gotPath)
	}
	if gotAuth != "Bearer "+testToken {
		t.Errorf("Authorization = %q，期望 Bearer <token>", gotAuth)
	}
	if gotBody["channel"] != "C0123ABCD" {
		t.Errorf("channel = %v", gotBody["channel"])
	}
	text, _ := gotBody["text"].(string)
	if !strings.Contains(text, "标题") || !strings.Contains(text, "正文") || !strings.Contains(text, "https://example.com") {
		t.Errorf("上游收到的 text = %q", text)
	}
}

// Webhook 模式：不打 Web API，直接 POST 到 hook 地址。
func TestSendWebhook(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	res, err := s.Send(context.Background(), map[string]string{
		"send_mode":   "webhook",
		"webhook_url": srv.URL + "/services/T/B/x",
	}, adapter.Message{Content: "正文"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "" {
		t.Errorf("Webhook 模式不应有消息 ID，实际 %q", res.PlatformMsgID)
	}
	if gotPath != "/services/T/B/x" {
		t.Errorf("请求路径 = %q", gotPath)
	}
	if !strings.Contains(gotBody, "正文") {
		t.Errorf("上游收到的报文 = %q", gotBody)
	}
}

// Slack 的失败大多是 HTTP 200 + ok:false，必须解包后才能正确分类。
func TestSendErrorKind(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"invalid_auth", http.StatusOK, `{"ok":false,"error":"invalid_auth"}`, adapter.ErrConfig},
		{"not_in_channel", http.StatusOK, `{"ok":false,"error":"not_in_channel"}`, adapter.ErrConfig},
		{"channel_not_found", http.StatusOK, `{"ok":false,"error":"channel_not_found"}`, adapter.ErrInvalid},
		{"msg_too_long", http.StatusOK, `{"ok":false,"error":"msg_too_long"}`, adapter.ErrContent},
		{"internal_error", http.StatusOK, `{"ok":false,"error":"internal_error"}`, adapter.ErrRetryable},
		{"429", http.StatusTooManyRequests, `{"ok":false,"error":"ratelimited"}`, adapter.ErrRetryable},
		{"503", http.StatusServiceUnavailable, ``, adapter.ErrRetryable},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		t.Setenv("NH_SLACK_API_BASE", srv.URL)
		s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
		_, err := s.Send(context.Background(), map[string]string{
			"send_mode": "bot", "bot_token": testToken, "channel": "C0123ABCD",
		}, adapter.Message{Content: "x"})
		srv.Close()
		if err == nil {
			t.Fatalf("%s: 期望返回错误", c.name)
		}
		if !errors.Is(err, c.want) {
			t.Errorf("%s: 错误分类 = %v，期望 %v", c.name, err, c.want)
		}
	}
}

// Webhook 返回错误文本（非 ok）时也要归类，否则会被当成空响应成功。
func TestWebhookError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("invalid_token"))
	}))
	defer srv.Close()

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"send_mode":   "webhook",
		"webhook_url": srv.URL + "/hook",
	}, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("期望返回错误")
	}
	if !errors.Is(err, adapter.ErrConfig) {
		t.Errorf("错误分类 = %v，期望 ErrConfig", err)
	}
}

// 429 的退避值要能被引擎读到。
func TestRateLimitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"send_mode": "bot", "bot_token": testToken, "channel": "C0123ABCD",
	}, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("期望返回错误")
	}
	if d := adapter.RetryAfterOf(err); d.Seconds() < 2 {
		t.Errorf("RetryAfter = %v，期望 ≥2s", d)
	}
}

// 列举频道要能降级：私密频道权限不足时退回只列公开频道，
// 私聊拉不到也不该让整页失败——否则只装了 channels:read 的机器人「获取频道」永远报错。
func TestConversationsDegrade(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		types, _ := body["types"].(string)
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch types {
		case "public_channel,private_channel":
			_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
		case "public_channel":
			_, _ = w.Write([]byte(`{"ok":true,"channels":[
				{"id":"C001","name":"general","is_channel":true,"is_member":true},
				{"id":"C002","name":"random","is_channel":true,"is_member":false}]}`))
		case "im,mpim":
			_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":false,"error":"unexpected_types"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	api := newAPI(&contract.Env{HTTP: srv.Client()}, testToken)
	list, truncated, notes, err := api.conversations(context.Background())
	if err != nil {
		t.Fatalf("conversations 失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("列出 %d 个会话，期望 2 个（公开频道）", len(list))
	}
	if truncated {
		t.Error("两个频道不该标记为截断")
	}
	if len(notes) == 0 {
		t.Error("权限不足时应给出提示，实际没有")
	}
	if calls != 3 {
		t.Errorf("上游被调用 %d 次，期望 3 次（两类频道 + 私聊）", calls)
	}
}

// 只给了 chat:write、连 channels:read 都没有时，必须直接说清缺哪个 scope，
// 而不是甩一句 missing_scope 让用户去猜——这是最常见的接入卡点。
func TestConversationsMissingReadScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope","needed":"channels:read","provided":"chat:write"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	api := newAPI(&contract.Env{HTTP: srv.Client()}, testToken)
	_, _, _, err := api.conversations(context.Background())
	if err == nil {
		t.Fatal("只有 chat:write 时读频道应失败")
	}
	var ade *adapter.Error
	if !errors.As(err, &ade) || !errors.Is(ade.Kind, adapter.ErrConfig) {
		t.Fatalf("应归类为 ErrConfig（重试无用），实际 %v", err)
	}
	if got := ade.Code; got != "missing_scope" {
		t.Errorf("错误码 = %q，期望 missing_scope（要保留上游原文便于排查）", got)
	}
	if !strings.Contains(err.Error(), "channels:read") {
		t.Errorf("错误信息应带上缺失的 scope 名，实际：%v", err)
	}
}

// 用户 ID 投递：必须先 conversations.open 换出 DM 频道，再往该频道发。
// 这是「对方从没跟机器人说过话也能收私聊」的关键路径。
func TestSendToUserID(t *testing.T) {
	var paths []string
	var dmChannel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.open":
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), "U0123ABCD") {
				t.Errorf("conversations.open 请求体应带用户 ID，实际 %s", raw)
			}
			_, _ = w.Write([]byte(`{"ok":true,"channel":{"id":"D0123ABCD"}}`))
		case "/chat.postMessage":
			var body map[string]any
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			dmChannel, _ = body["channel"].(string)
			_, _ = w.Write([]byte(`{"ok":true,"channel":"D0123ABCD","ts":"1712345678.000200"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":false,"error":"unexpected_method"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	res, err := s.Send(context.Background(), map[string]string{
		"send_mode": "bot", "bot_token": testToken, "channel": "U0123ABCD",
	}, adapter.Message{Content: "私聊测试"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "1712345678.000200" {
		t.Errorf("PlatformMsgID = %q，期望 ts", res.PlatformMsgID)
	}
	if len(paths) != 2 || paths[0] != "/conversations.open" || paths[1] != "/chat.postMessage" {
		t.Fatalf("调用序列 = %v，期望 conversations.open → chat.postMessage", paths)
	}
	if dmChannel != "D0123ABCD" {
		t.Errorf("chat.postMessage 的 channel = %q，期望换出的 D0123ABCD", dmChannel)
	}
}

// open 失败时要把 Slack 的原始错误码保留下来，方便定位是否缺 im:write。
func TestSendToUserIDOpenFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope","needed":"im:write"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"send_mode": "bot", "bot_token": testToken, "channel": "U0123ABCD",
	}, adapter.Message{Content: "私聊测试"})
	if err == nil {
		t.Fatal("缺 im:write 时应失败")
	}
	var ade *adapter.Error
	if !errors.As(err, &ade) || !errors.Is(ade.Kind, adapter.ErrConfig) {
		t.Fatalf("应归类为 ErrConfig，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "im:write") {
		t.Errorf("错误信息应提示缺 im:write，实际 %v", err)
	}
}

// 应用没开 Messages Tab 时，私聊会被 Slack 拒掉。
// 这类错误重试无用，必须归到 ErrConfig 并把「去 App Home 打开」写进提示。
func TestSendMessagesTabDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/conversations.open" {
			_, _ = w.Write([]byte(`{"ok":true,"channel":{"id":"D0123ABCD"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":false,"error":"messages_tab_disabled"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "slack_bot")
	_, err := s.Send(context.Background(), map[string]string{
		"send_mode": "bot", "bot_token": testToken, "channel": "U0123ABCD",
	}, adapter.Message{Content: "私聊测试"})
	if err == nil {
		t.Fatal("Messages Tab 关闭时应失败")
	}
	var ade *adapter.Error
	if !errors.As(err, &ade) || !errors.Is(ade.Kind, adapter.ErrConfig) {
		t.Fatalf("应归类为 ErrConfig（重试无用），实际 %v", err)
	}
	if !strings.Contains(err.Error(), "Messages Tab") {
		t.Errorf("提示应指向 App Home 的 Messages Tab，实际 %v", err)
	}
}

// 同一会话被 Slack 返回两次时，选择器里不能出现两行一样的频道。
func TestDedupeConversations(t *testing.T) {
	in := []conversation{
		{ID: "C1", Name: "general", IsChannel: true},
		{ID: "C2", Name: "ops", IsChannel: true, IsMember: true},
		{ID: "C1", Name: "general", IsChannel: true, IsMember: true}, // 重复项，且已加入
		{ID: "D1", IsIM: true},
	}
	out := dedupeConversations(in)
	if len(out) != 3 {
		t.Fatalf("去重后 %d 条，期望 3 条", len(out))
	}
	if !out[0].IsMember {
		t.Error("重复项应保留「已加入」的那条")
	}
}

// 缺 users:read 只给提示、不报错：手填用户 ID 仍然可用，选择器整体不该失败。
func TestUsersMissingScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope","needed":"users:read"}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	list, note := newAPI(&contract.Env{HTTP: srv.Client()}, testToken).users(context.Background())
	if len(list) != 0 {
		t.Errorf("缺权限时应返回空列表，实际 %d 条", len(list))
	}
	if !strings.Contains(note, "users:read") {
		t.Errorf("提示应点名 users:read，实际 %q", note)
	}
}

// 成员列表过滤掉机器人、已注销账号与 Slackbot，并挑出能认人的名字。
func TestUsersParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"members":[
			{"id":"U001","name":"alice","profile":{"display_name":"Alice","real_name":"Alice Li"}},
			{"id":"U002","name":"bob","profile":{"display_name":"","real_name":"Bob Chen"}},
			{"id":"U003","name":"carol","deleted":true},
			{"id":"U004","name":"bot","is_bot":true},
			{"id":"USLACKBOT","name":"slackbot"}
		]}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	list, note := newAPI(&contract.Env{HTTP: srv.Client()}, testToken).users(context.Background())
	if note != "" {
		t.Fatalf("正常返回不该有提示：%q", note)
	}
	if len(list) != 2 {
		t.Fatalf("过滤后 %d 条，期望 2 条（alice / bob）", len(list))
	}
	if got := list[0].displayName(); got != "Alice" {
		t.Errorf("显示名 = %q，期望 Alice", got)
	}
	if got := list[1].displayName(); got != "Bob Chen" {
		t.Errorf("没有显示名时应回落到真名，实际 %q", got)
	}
}

// 大工作区拉不完时要如实说明「只列了前 N 个」，否则用户会以为搜不到的人不存在。
func TestUsersTruncatedNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"members":[{"id":"U001","name":"a"}],
			"response_metadata":{"next_cursor":"next"}}`))
	}))
	defer srv.Close()
	t.Setenv("NH_SLACK_API_BASE", srv.URL)

	list, note := newAPI(&contract.Env{HTTP: srv.Client()}, testToken).users(context.Background())
	if len(list) != maxListPages {
		t.Fatalf("翻满 %d 页应得 %d 条，实际 %d 条", maxListPages, maxListPages, len(list))
	}
	if !strings.Contains(note, "前") {
		t.Errorf("截断时应提示只列出前 N 个，实际 %q", note)
	}
}
