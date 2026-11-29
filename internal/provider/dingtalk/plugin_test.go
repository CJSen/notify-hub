package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// 锁住契约最容易写错的点：New 非空、Name 与 Metadata.Name 一致、生命周期可调用，
// 并且必须实现 SenderProvider —— 否则通道类型下拉里看不到它。
func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "dingtalk" {
		t.Fatalf("Name() = %q，期望 %q（应来自 meta.json）", got, "dingtalk")
	}
	if got := p.Metadata().Name; got != p.Name() {
		t.Fatalf("Metadata().Name = %q 与 Name() = %q 不一致", got, p.Name())
	}
	if got := p.Metadata().DisplayName; got == "" {
		t.Fatal("Metadata().DisplayName 为空，meta.json 的 display_name 未生效")
	}
	sp, ok := p.(contract.SenderProvider)
	if !ok || sp.Sender() == nil {
		t.Fatal("未实现 SenderProvider，插件不会出现在新增通道的类型下拉里")
	}
	// meta.json 未写 channel_type，应等于 name。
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

// 密钥声明必须存在：漏了它，自定义密钥名会被当作普通配置明文回填。
func TestSecretFields(t *testing.T) {
	sf, ok := New(nil).(contract.SecretFieldsProvider)
	if !ok {
		t.Fatal("未实现 SecretFieldsProvider，密钥字段会被明文回填")
	}
	keys := sf.SecretFields()
	if len(keys) == 0 {
		t.Fatal("SecretFields 为空")
	}
	has := map[string]bool{}
	for _, k := range keys {
		has[k] = true
	}
	if !has["app_secret"] {
		t.Error("app_secret 未出现在 SecretFields，密钥会明文回填")
	}
	for _, k := range []string{"app_key", "target_id", "robot_code"} {
		if has[k] {
			t.Errorf("%s 是普通配置，不应出现在 SecretFields", k)
		}
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]string
		want bool
	}{
		{"群聊完整", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_type": "group", "target_id": "cidXXX=="}, true},
		{"单聊完整", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_type": "user", "target_id": "manager4220"}, true},
		{"缺 app_key", map[string]string{"app_secret": "s", "target_type": "group", "target_id": "cidXXX=="}, false},
		{"缺 app_secret", map[string]string{"app_key": "dingabc", "target_type": "group", "target_id": "cidXXX=="}, false},
		{"缺 target_id", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_type": "group"}, false},
		{"target_id 含空格", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_id": "cid XXX"}, false},
		{"target_type 非法回落单聊", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_type": "xxx", "target_id": "manager4220"}, true},
		{"缺省 target_type 按单聊", map[string]string{"app_key": "dingabc", "app_secret": "s", "target_id": "manager4220"}, true},
	}
	s := newSender(nil, "dingtalk")
	for _, c := range cases {
		err := s.Validate(c.cfg)
		if got := err == nil; got != c.want {
			t.Errorf("%s: Validate err=%v，期望通过=%v", c.name, err, c.want)
		}
	}
}

// 默认接收方式必须是单聊：扫码建好应用的人能直接发给自己，不必先把机器人拉进群。
func TestDefaultsTargetUser(t *testing.T) {
	if got := Defaults()["target_type"]; got != TargetUser {
		t.Errorf("Defaults.target_type = %q，期望 %q", got, TargetUser)
	}
	if got := TargetTypeOrDefault(""); got != TargetUser {
		t.Errorf("TargetTypeOrDefault(\"\") = %q，期望 %q", got, TargetUser)
	}
	if got := TargetTypeOrDefault("GROUP"); got != TargetGroup {
		// 大小写不该改变语义：只有值不认识时才回落单聊。
		t.Errorf("TargetTypeOrDefault(\"GROUP\") = %q，期望 %q", got, TargetGroup)
	}
	if got := TargetTypeOrDefault("group"); got != TargetGroup {
		t.Errorf("TargetTypeOrDefault(\"group\") = %q，期望 %q", got, TargetGroup)
	}
}

// 假上游同时扮演 token 与发送接口，验证报文、鉴权头与 processQueryKey 透传。
func TestSendGroup(t *testing.T) {
	var got map[string]any
	var tokenHeader string
	tokenCalls := int32(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			atomic.AddInt32(&tokenCalls, 1)
			_, _ = w.Write([]byte(`{"accessToken":"tk-1","expireIn":7200}`))
		case "/v1.0/robot/groupMessages/send":
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &got)
			tokenHeader = r.Header.Get("x-acs-dingtalk-access-token")
			_, _ = w.Write([]byte(`{"processQueryKey":"pqk-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("NH_DINGTALK_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "dingtalk")
	res, err := s.Send(context.Background(), map[string]string{
		"app_key": "dingabc", "app_secret": "sec",
		"target_type": "group", "target_id": "cidXXX==",
	}, adapter.Message{Title: "标题", Content: "正文", Link: "https://example.com"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "pqk-1" {
		t.Errorf("PlatformMsgID = %q，期望 pqk-1", res.PlatformMsgID)
	}
	if tokenHeader != "tk-1" {
		t.Errorf("x-acs-dingtalk-access-token = %q，期望 tk-1", tokenHeader)
	}
	if got["msgKey"] != "sampleMarkdown" {
		t.Errorf("msgKey = %v，期望 sampleMarkdown", got["msgKey"])
	}
	if got["openConversationId"] != "cidXXX==" {
		t.Errorf("openConversationId = %v", got["openConversationId"])
	}
	// robot_code 缺省应等于 app_key。
	if got["robotCode"] != "dingabc" {
		t.Errorf("robotCode = %v，期望回落为 app_key", got["robotCode"])
	}
	param, _ := got["msgParam"].(string)
	var inner map[string]string
	if err := json.Unmarshal([]byte(param), &inner); err != nil {
		t.Fatalf("msgParam 不是 JSON 字符串: %v (%q)", err, param)
	}
	if inner["title"] != "标题" {
		t.Errorf("msgParam.title = %q", inner["title"])
	}
	if !strings.Contains(inner["text"], "正文") {
		t.Errorf("msgParam.text 缺少正文: %q", inner["text"])
	}
	// 裸链接应转成可点的 Markdown 链接。
	if !strings.Contains(inner["text"], "[查看详情](https://example.com)") {
		t.Errorf("msgParam.text 里的链接未转换为 Markdown 链接: %q", inner["text"])
	}
	// 第二次投递必须复用缓存 token。
	if _, err := s.Send(context.Background(), map[string]string{
		"app_key": "dingabc", "app_secret": "sec", "target_type": "group", "target_id": "cidXXX==",
	}, adapter.Message{Content: "x"}); err != nil {
		t.Fatalf("第二次 Send 失败: %v", err)
	}
	if n := atomic.LoadInt32(&tokenCalls); n != 1 {
		t.Errorf("token 接口被调用 %d 次，期望 1 次（缓存应命中）", n)
	}
}

// 单聊走 batchSend：userIds 是数组，msgType=text 时 msgKey 应为 sampleText。
func TestSendUserText(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			_, _ = w.Write([]byte(`{"accessToken":"tk","expireIn":7200}`))
		case "/v1.0/robot/oToMessages/batchSend":
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &got)
			_, _ = w.Write([]byte(`{"processQueryKey":"pqk-oto"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("NH_DINGTALK_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "dingtalk")
	res, err := s.Send(context.Background(), map[string]string{
		"app_key": "dingabc", "app_secret": "sec", "robot_code": "robot-1",
		"target_type": "user", "target_id": "manager4220", "msg_type": "text",
	}, adapter.Message{Content: "正文"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.PlatformMsgID != "pqk-oto" {
		t.Errorf("PlatformMsgID = %q", res.PlatformMsgID)
	}
	if got["msgKey"] != "sampleText" {
		t.Errorf("msgKey = %v，期望 sampleText", got["msgKey"])
	}
	if got["robotCode"] != "robot-1" {
		t.Errorf("robotCode = %v，期望显式值 robot-1", got["robotCode"])
	}
	ids, _ := got["userIds"].([]any)
	if len(ids) != 1 || ids[0] != "manager4220" {
		t.Errorf("userIds = %v，期望 [manager4220]", got["userIds"])
	}
}

// 批量接口用 200 + invalidStaffIdList 表达「没发出去」，必须判成 invalid_target。
func TestSendUserInvalidStaff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			_, _ = w.Write([]byte(`{"accessToken":"tk","expireIn":7200}`))
		default:
			_, _ = w.Write([]byte(`{"processQueryKey":"","invalidStaffIdList":["managerX"]}`))
		}
	}))
	defer srv.Close()
	t.Setenv("NH_DINGTALK_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "dingtalk")
	_, err := s.Send(context.Background(), map[string]string{
		"app_key": "dingabc", "app_secret": "sec", "target_type": "user", "target_id": "managerX",
	}, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("期望返回错误")
	}
	if !errors.Is(err, adapter.ErrInvalid) {
		t.Errorf("错误分类 = %v，期望 ErrInvalid", err)
	}
}

// token 被提前作废：清缓存重试一次即成功，且不应把错误抛给引擎。
func TestTokenInvalidRetry(t *testing.T) {
	tokenCalls := int32(0)
	sendCalls := int32(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			atomic.AddInt32(&tokenCalls, 1)
			_, _ = w.Write([]byte(`{"accessToken":"tk-new","expireIn":7200}`))
		default:
			if atomic.AddInt32(&sendCalls, 1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"invalidParameter.token.invalid","message":"无授权的token"}`))
				return
			}
			_, _ = w.Write([]byte(`{"processQueryKey":"pqk-2"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("NH_DINGTALK_BASE", srv.URL)

	s := newSender(&contract.Env{HTTP: srv.Client()}, "dingtalk")
	res, err := s.Send(context.Background(), map[string]string{
		"app_key": "dingabc", "app_secret": "sec", "target_type": "group", "target_id": "cidXXX==",
	}, adapter.Message{Content: "x"})
	if err != nil {
		t.Fatalf("Send 失败（应重试成功）: %v", err)
	}
	if res.PlatformMsgID != "pqk-2" {
		t.Errorf("PlatformMsgID = %q", res.PlatformMsgID)
	}
	if n := atomic.LoadInt32(&tokenCalls); n != 2 {
		t.Errorf("token 接口被调用 %d 次，期望 2 次（失效后应重新换取）", n)
	}
}

// 错误分类错了会导致「该重试的不重试」或「永久失败被反复重试」。
// 钉钉的限流与内容被拒都是 HTTP 400，必须靠 code 区分。
func TestClassify(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
		want   error
	}{
		{"5xx", http.StatusInternalServerError, "system.error", adapter.ErrRetryable},
		{"限流 429", http.StatusTooManyRequests, "send.too.fast", adapter.ErrRetryable},
		{"限流 400", http.StatusBadRequest, "send.too.fast", adapter.ErrRetryable},
		{"群限流", http.StatusBadRequest, "too.many.group", adapter.ErrRetryable},
		{"凭证错", http.StatusBadRequest, "invalidParameter.token.invalid", adapter.ErrConfig},
		{"密钥错", http.StatusBadRequest, "InvalidClientIdOrSecret", adapter.ErrConfig},
		{"不允许单聊", http.StatusBadRequest, "chatbotId.notAllow.sendOTO", adapter.ErrConfig},
		{"机器人不在群", http.StatusBadRequest, "invalidParameter.robotCode.auth", adapter.ErrConfig},
		{"被禁言", http.StatusForbidden, "bot.forbidden.sendMessage", adapter.ErrConfig},
		{"内容超长", http.StatusBadRequest, "invalidParameter.msgParam.tooLong", adapter.ErrContent},
		{"非法外链", http.StatusBadRequest, "contain.unsafe.url", adapter.ErrContent},
		{"群 id 无效", http.StatusBadRequest, "invalid.openConversationId", adapter.ErrInvalid},
		{"成员不存在", http.StatusBadRequest, "staffId.notExisted", adapter.ErrInvalid},
	}
	for _, c := range cases {
		err := classify(&apiError{Code: c.code, Msg: "上游报错", HTTPStatus: c.status})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: 分类 = %v，期望 %v", c.name, err, c.want)
		}
	}
	// 连网错误（非 apiError）默认可重试。
	if err := classify(errors.New("dial tcp: i/o timeout")); !errors.Is(err, adapter.ErrRetryable) {
		t.Errorf("连网错误分类 = %v，期望 ErrRetryable", err)
	}
}

// ---- 扫码创建应用（device flow）----
//
// 三个接口都在 oapi 域、用 errcode 信封：init 换 nonce、begin 出码、poll 取凭证。
// 假服务器的 handler 按「第几次 poll」决定响应，够覆盖等待→成功、失败、过期三种走向。

func newRegistrar(t *testing.T, h func(path string, poll int32, body map[string]string) map[string]any) *Registrar {
	t.Helper()
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q，期望 application/json", ct)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("请求体不是 JSON: %v", err)
		}
		n := atomic.LoadInt32(&polls)
		if r.URL.Path == "/app/registration/poll" {
			atomic.AddInt32(&polls, 1)
		}
		_ = json.NewEncoder(w).Encode(h(r.URL.Path, n, body))
	}))
	t.Cleanup(srv.Close)

	r := NewRegistrar(srv.Client(), srv.URL)
	// 测试里把节奏压到毫秒；begin 不回 interval，才会用上这个值。
	r.interval = 2 * time.Millisecond
	r.timeout = 5 * time.Second
	return r
}

func waitReg(t *testing.T, r *Registrar, id string) regResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := r.Get(id)
		if err != nil {
			t.Fatalf("Get 失败: %v", err)
		}
		if res.Status != StatusRunning {
			return res
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("5s 内没有离开 running 状态")
	return regResult{}
}

// beginOK 返回一份合法的出码响应。
func beginOK(interval int) map[string]any {
	m := map[string]any{
		"errcode":                   0,
		"errmsg":                    "ok",
		"device_code":               "dc-1",
		"user_code":                 "ABCD-EFGH",
		"verification_uri":          "https://open-dev.dingtalk.com/openapp/registration/openClaw",
		"verification_uri_complete": "https://open-dev.dingtalk.com/openapp/registration/openClaw?user_code=ABCD-EFGH",
		"expires_in":                7200,
	}
	if interval > 0 {
		m["interval"] = interval
	}
	return m
}

// 正常路径：先 WAITING 再 SUCCESS，凭证与扫码人身份都要带回来。
func TestRegisterFound(t *testing.T) {
	r := newRegistrar(t, func(path string, poll int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "errmsg": "ok", "nonce": "nr_1"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		if poll == 0 {
			return map[string]any{"errcode": 0, "errmsg": "ok", "status": "WAITING"}
		}
		return map[string]any{
			"errcode": 0, "errmsg": "ok", "status": "SUCCESS",
			"client_id": "ding_scanned", "client_secret": "sec-scanned",
			"user_id": "manager4220", "nick": "张三",
		}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if !strings.Contains(st.QRURL, "user_code=ABCD-EFGH") {
		t.Errorf("二维码内容 = %q，期望携带 user_code", st.QRURL)
	}
	if !strings.HasPrefix(st.QRPNG, "data:image/png;base64,") {
		t.Error("二维码不是 PNG data URL")
	}
	if st.UserCode != "ABCD-EFGH" {
		t.Errorf("user_code = %q", st.UserCode)
	}

	res := waitReg(t, r, st.ID)
	if res.Status != StatusFound {
		t.Fatalf("状态 = %q（%s），期望 found", res.Status, res.Message)
	}
	if res.AppKey != "ding_scanned" || res.AppSecret != "sec-scanned" {
		t.Errorf("凭证 = %q/%q，回填会失败", res.AppKey, res.AppSecret)
	}
	if res.UserID != "manager4220" {
		t.Errorf("user_id = %q，扫码人身份丢了就没法自动填单聊目标", res.UserID)
	}
}

// init 就被拒（source 不被接受）：Start 必须直接报错，而不是发一张扫了也没用的二维码。
func TestRegisterInitRejected(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 40078, "errmsg": "invalid source"}
		}
		return beginOK(0)
	})
	defer r.Close()

	if _, err := r.Start(context.Background()); err == nil {
		t.Fatal("init 被拒时 Start 应返回错误")
	} else if !strings.Contains(err.Error(), "invalid source") {
		t.Errorf("err = %v，期望带上钉钉的原始说明", err)
	}
}

// 手机端点了取消：FAIL + fail_reason，应当停在 error 而不是空转到超时。
func TestRegisterFail(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/begin" {
			return beginOK(0)
		}
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 0, "nonce": "nr_2"}
		}
		return map[string]any{"errcode": 0, "status": "FAIL", "fail_reason": "用户拒绝创建应用"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusError {
		t.Fatalf("状态 = %q，期望 error", res.Status)
	}
	if !strings.Contains(res.Message, "用户拒绝创建应用") {
		t.Errorf("message = %q，期望透出 fail_reason", res.Message)
	}
}

// EXPIRED 要归为 timeout，让前端露出「重新生成」而不是「重试」。
func TestRegisterExpired(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/begin" {
			return beginOK(0)
		}
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 0, "nonce": "nr_3"}
		}
		return map[string]any{"errcode": 0, "status": "EXPIRED"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusTimeout {
		t.Fatalf("状态 = %q，期望 timeout", res.Status)
	}
	if !strings.Contains(res.Message, "过期") {
		t.Errorf("message = %q，期望提示已过期", res.Message)
	}
}

// device_code 失效时钉钉给的是 FAIL + "invalid device_code: ..."，
// 这种只能重新出码，不能当成「再等等」，所以同样归 timeout。
func TestRegisterInvalidDeviceCode(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/begin" {
			return beginOK(0)
		}
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 0, "nonce": "nr_4"}
		}
		return map[string]any{
			"errcode": 0, "status": "FAIL",
			"fail_reason": "invalid device_code: invalid device_code",
		}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusTimeout {
		t.Fatalf("状态 = %q（%s），期望 timeout", res.Status, res.Message)
	}
	if strings.Contains(res.Message, "invalid device_code") {
		t.Errorf("message = %q，不该把上游原文直接抛给用户", res.Message)
	}
}

// 轮询连续失败 3 次才判错：一次网络抖动不该毁掉整个扫码。
func TestRegisterPollErrorRetries(t *testing.T) {
	var calls int32
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/begin" {
			return beginOK(0)
		}
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 0, "nonce": "nr_5"}
		}
		atomic.AddInt32(&calls, 1)
		return map[string]any{"errcode": 50000, "errmsg": "system error"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusError {
		t.Fatalf("状态 = %q，期望 error", res.Status)
	}
	if n := atomic.LoadInt32(&calls); n != regMaxErr {
		t.Errorf("poll 被调用 %d 次，期望 %d 次后放弃", n, regMaxErr)
	}
}

// 关闭弹窗必须能真的停掉后台轮询，否则会白跑到超时。
func TestRegisterCancel(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		if path == "/app/registration/begin" {
			return beginOK(0)
		}
		if path == "/app/registration/init" {
			return map[string]any{"errcode": 0, "nonce": "nr_6"}
		}
		return map[string]any{"errcode": 0, "status": "WAITING"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if err := r.Cancel(st.ID); err != nil {
		t.Fatalf("Cancel 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusCanceled {
		t.Fatalf("状态 = %q，期望 canceled", res.Status)
	}
	if _, err := r.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(未知 id) = %v，期望 ErrNotFound", err)
	}
}

// begin 未给 interval 时用本地默认值；给了就必须照它给的节奏，且不能小于 1 秒。
func TestRegisterInterval(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_7"}
		case "/app/registration/begin":
			return beginOK(3)
		}
		return map[string]any{"errcode": 0, "status": "WAITING"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer r.Cancel(st.ID)
	if st.Interval != "3" {
		t.Errorf("interval = %q，期望沿用 begin 返回的 3", st.Interval)
	}
}

// 真实链路不会从 WAITING 直接跳到 SUCCESS：手机扫完先回 SCANNED（文档里没写），
// 再 CREATING，最后才 SUCCESS。早期版本把 SCANNED 当「未知状态」判错，于是
// 手机上应用已经建好、页面上却报「钉钉返回未知状态：SCANNED」。这条钉住该回归。
func TestRegisterScannedThenSuccess(t *testing.T) {
	r := newRegistrar(t, func(path string, poll int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_8"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		switch poll {
		case 0:
			return map[string]any{"errcode": 0, "status": "SCANNED"}
		case 1:
			return map[string]any{"errcode": 0, "status": "CREATING"}
		}
		return map[string]any{
			"errcode": 0, "status": "SUCCESS",
			"client_id": "ding_scanned", "client_secret": "sec-scanned",
		}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusFound {
		t.Fatalf("状态 = %q（%s），SCANNED 之后必须继续等而不是判错", res.Status, res.Message)
	}
	if res.AppKey != "ding_scanned" {
		t.Errorf("app_key = %q", res.AppKey)
	}
}

// 终态名可能扩展：只要响应里带了凭证，就不该因为 status 不认识而判错。
func TestRegisterCredentialBeatsStatusName(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_9"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		// 故意用一个我们没枚举过的状态名，同时带上凭证。
		return map[string]any{
			"errcode": 0, "status": "CREATED",
			"client_id": "ding_x", "client_secret": "sec_x",
		}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusFound || res.AppKey != "ding_x" || res.AppSecret != "sec_x" {
		t.Fatalf("拿到的结果 = %+v，带凭证时就该判成功", res)
	}
}

// 用户在手机上点取消：结束流程并明确告诉他「是你取消的」，而不是让他对着二维码继续等。
func TestRegisterCanceledOnPhone(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_10"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		return map[string]any{"errcode": 0, "status": "CANCELED"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusError {
		t.Fatalf("状态 = %q，期望 error", res.Status)
	}
	if !strings.Contains(res.Message, "取消") {
		t.Errorf("message = %q，期望提示已在手机上取消", res.Message)
	}
}

// 一直见到不认识的状态时不能早早判错，而要等到超时，并在文案里留下最近状态，
// 这样排查时能看出是卡在扫码确认还是卡在建应用。
func TestRegisterUnknownStatePollsUntilTimeout(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_11"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		return map[string]any{"errcode": 0, "status": "SCANNING"}
	})
	defer r.Close()
	r.timeout = 80 * time.Millisecond

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusTimeout {
		t.Fatalf("状态 = %q（%s），未知中间态要一直等到超时", res.Status, res.Message)
	}
	if !strings.Contains(res.Message, "SCANNING") {
		t.Errorf("message = %q，期望带上最近状态便于排查", res.Message)
	}
}

// 网关换命名风格也不该让用户白扫一次码：驼峰字段同样要认。
func TestRegisterCamelCaseCredential(t *testing.T) {
	r := newRegistrar(t, func(path string, _ int32, _ map[string]string) map[string]any {
		switch path {
		case "/app/registration/init":
			return map[string]any{"errcode": 0, "nonce": "nr_12"}
		case "/app/registration/begin":
			return beginOK(0)
		}
		return map[string]any{"errcode": 0, "status": "SUCCESS", "clientId": "ding_c", "clientSecret": "sec_c"}
	})
	defer r.Close()

	st, err := r.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	res := waitReg(t, r, st.ID)
	if res.Status != StatusFound || res.AppKey != "ding_c" || res.AppSecret != "sec_c" {
		t.Fatalf("结果 = %+v，驼峰凭证也要能取到", res)
	}
}
