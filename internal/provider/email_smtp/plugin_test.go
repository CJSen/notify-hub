package email_smtp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

/* ---------------- 假 SMTP 服务器 ---------------- */

// fakeSMTP 是一个只实现「EHLO / AUTH / MAIL / RCPT / DATA / QUIT」的最小服务器，
// 用来验证真实链路：连上→认证→投递，而不是把 Send 里的逻辑替换成假实现。
type fakeSMTP struct {
	ln   net.Listener
	user string
	pass string
	// rcptCode / rcptMsg 非 0 时让 RCPT 直接失败，用于验证错误分类。
	rcptCode int
	rcptMsg  string
	dataCode int
	dataMsg  string
	// onlyLogin 让 EHLO 只公布 LOGIN，用于验证机制选择。
	onlyLogin bool

	mu   sync.Mutex
	msgs []string
	auth []string // 收到的 AUTH 机制，按连接顺序
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	f := &fakeSMTP{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeSMTP) hostPort() (string, string) {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())
	return host, port
}

func (f *fakeSMTP) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.msgs...)
}

func (f *fakeSMTP) authMechs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auth...)
}

func reply(w *bufio.Writer, s string) error {
	if _, err := w.WriteString(s + "\r\n"); err != nil {
		return err
	}
	return w.Flush()
}

func (f *fakeSMTP) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	if reply(w, "220 fake.local ESMTP ready") != nil {
		return
	}

	var data bytes.Buffer
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		if inData {
			if line == ".\r\n" {
				inData = false
				f.mu.Lock()
				f.msgs = append(f.msgs, data.String())
				f.mu.Unlock()
				data.Reset()
				_ = reply(w, "250 2.0.0 Ok: queued as NH1")
				continue
			}
			// 去掉 SMTP 的点复制（dot-stuffing）
			data.WriteString(strings.TrimPrefix(line, "."))
			continue
		}

		upper := strings.ToUpper(strings.TrimRight(line, "\r\n"))
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			_ = reply(w, "250-fake.local\r\n250-SIZE 10485760\r\n"+f.authLine()+"250 8BITMIME")
		case strings.HasPrefix(upper, "HELO"):
			_ = reply(w, "250 fake.local")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			f.recordMech("PLAIN")
			fields := strings.Fields(line)
			var raw []byte
			if len(fields) >= 3 {
				raw, _ = base64.StdEncoding.DecodeString(fields[2])
			}
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && f.check(parts[1], parts[2]) {
				_ = reply(w, "235 2.7.0 Authentication successful")
			} else {
				_ = reply(w, "535 5.7.8 Authentication credentials invalid")
			}
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			f.recordMech("LOGIN")
			_ = reply(w, "334 VXNlcm5hbWU6")
			u, _ := r.ReadString('\n')
			_ = reply(w, "334 UGFzc3dvcmQ6")
			p, _ := r.ReadString('\n')
			user, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(u))
			pass, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(p))
			if f.check(string(user), string(pass)) {
				_ = reply(w, "235 2.7.0 Authentication successful")
			} else {
				_ = reply(w, "535 5.7.8 Authentication credentials invalid")
			}
		case strings.HasPrefix(upper, "MAIL FROM"):
			_ = reply(w, "250 2.1.0 Ok")
		case strings.HasPrefix(upper, "RCPT TO"):
			if f.rcptCode != 0 && f.rcptCode != 250 {
				_ = reply(w, strconv.Itoa(f.rcptCode)+" "+f.rcptMsg)
				continue
			}
			_ = reply(w, "250 2.1.5 Ok")
		case upper == "DATA":
			if f.dataCode != 0 && f.dataCode != 250 {
				_ = reply(w, strconv.Itoa(f.dataCode)+" "+f.dataMsg)
				continue
			}
			inData = true
			_ = reply(w, "354 End data with <CR><LF>.<CR><LF>")
		case upper == "NOOP", upper == "RSET":
			_ = reply(w, "250 2.0.0 Ok")
		case upper == "QUIT":
			_ = reply(w, "221 2.0.0 Bye")
			return
		default:
			_ = reply(w, "500 5.5.2 Command unrecognized")
		}
	}
}

func (f *fakeSMTP) recordMech(m string) {
	f.mu.Lock()
	f.auth = append(f.auth, m)
	f.mu.Unlock()
}

// authLine 返回 EHLO 里的 AUTH 能力行（带结尾 CRLF）。
func (f *fakeSMTP) authLine() string {
	if f.onlyLogin {
		return "250-AUTH LOGIN\r\n"
	}
	return "250-AUTH PLAIN LOGIN\r\n"
}

func (f *fakeSMTP) check(user, pass string) bool {
	if f.user == "" {
		return true
	}
	return user == f.user && pass == f.pass
}

// baseCfg 用假服务器的地址拼一份可直接投递的配置。
func baseCfg(t *testing.T, f *fakeSMTP) map[string]string {
	t.Helper()
	host, port := f.hostPort()
	return map[string]string{
		"host":     host,
		"port":     port,
		"tls_mode": TLSNone,
		"from":     "notify@example.com",
		"to":       "ops@example.com, oncall@example.com",
	}
}

/* ---------------- 契约 ---------------- */

func TestPluginContract(t *testing.T) {
	p := New(nil)
	if p == nil {
		t.Fatal("New(nil) 返回了 nil")
	}
	if got := p.Name(); got != "email_smtp" {
		t.Fatalf("Name() = %q，期望 email_smtp（应来自 meta.json）", got)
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
	if got := sp.Sender().Type(); got != "email_smtp" {
		t.Fatalf("Sender().Type() = %q，期望 email_smtp", got)
	}
	// 平台上限与 PRD 8.7 / 限流表对齐：正文 30000 rune、10 封/分。
	if got := sp.Sender().MaxChars(); got != maxChars {
		t.Fatalf("MaxChars() = %d，期望 %d", got, maxChars)
	}
	if got := sp.Sender().Rate().PerMinute; got != ratePM {
		t.Fatalf("Rate().PerMinute = %v，期望 %v", got, ratePM)
	}
	if ap, ok := p.(contract.AdminProvider); !ok || ap.WebUI() == nil {
		t.Fatal("未实现 AdminProvider/WebUI，管理页不会挂载")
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
		t.Fatal("未实现 SecretFieldsProvider，密码会被明文回填")
	}
	found := false
	for _, k := range sf.SecretFields() {
		if k == "password" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SecretFields 未包含 password：%v", sf.SecretFields())
	}
}

/* ---------------- 配置 ---------------- */

func TestParseConfigDefaults(t *testing.T) {
	c := ParseConfig(map[string]string{"host": "smtp.qq.com", "username": "a@qq.com"})
	if c.Port != portStartTLS {
		t.Errorf("缺省端口 = %d，期望 STARTTLS 的 %d", c.Port, portStartTLS)
	}
	if c.From != "a@qq.com" {
		t.Errorf("from 应回落到用户名，实际 %q", c.From)
	}
	if c.Format != FormatText {
		t.Errorf("缺省正文格式 = %q，期望 text", c.Format)
	}

	c = ParseConfig(map[string]string{"host": "smtp.qq.com", "tls_mode": "ssl"})
	if c.Port != portSSL {
		t.Errorf("ssl 缺省端口 = %d，期望 %d", c.Port, portSSL)
	}
	c = ParseConfig(map[string]string{"host": "SMTPS://smtp.example.com:2525/", "port": "2526"})
	if c.Host != "smtp.example.com" {
		t.Errorf("host 归一化失败：%q", c.Host)
	}
	if c.Port != 2526 {
		t.Errorf("port 字段应优先于 host 里的端口：%d", c.Port)
	}
	// host 里带了端口而 port 字段为空时，沿用 host 里的端口。
	c = ParseConfig(map[string]string{"host": "smtp.example.com:2525"})
	if c.Port != 2525 {
		t.Errorf("应沿用 host 里的端口：%d", c.Port)
	}
}

// raw() 是「解析后的配置」与「持久化键值」之间唯一的转换点：
// 管理接口靠它把库里补齐的密码交给 Sender，字段漏一个就会造成试发失败或参数丢失。
func TestRawRoundTrip(t *testing.T) {
	in := map[string]string{
		"host": "smtp.example.com", "port": "2525", "tls_mode": TLSSSL,
		"username": "notify@example.com", "password": "auth-code",
		"from": "notify@example.com", "from_name": "notify-hub",
		"to": "a@x.com, b@y.com", "cc": "c@z.com",
		"subject_prefix": "[prod] ", "format": FormatHTML, "tls_skip_verify": "true",
	}
	first := ParseConfig(in)
	second := ParseConfig(first.raw())

	if first.Host != second.Host || first.Port != second.Port || first.TLSMode != second.TLSMode {
		t.Errorf("连接参数未往返：%+v → %+v", first, second)
	}
	if first.Username != second.Username || first.Password != second.Password {
		t.Errorf("凭证未往返：username=%q password=%q", second.Username, second.Password)
	}
	if first.From != second.From || first.FromName != second.FromName {
		t.Errorf("发件人未往返：%q / %q", second.From, second.FromName)
	}
	if strings.Join(first.To, ",") != strings.Join(second.To, ",") {
		t.Errorf("收件人未往返：%v → %v", first.To, second.To)
	}
	if strings.Join(first.Cc, ",") != strings.Join(second.Cc, ",") {
		t.Errorf("抄送未往返：%v → %v", first.Cc, second.Cc)
	}
	if first.SubjectPrefix != second.SubjectPrefix {
		t.Errorf("主题前缀未往返：%q → %q", first.SubjectPrefix, second.SubjectPrefix)
	}
	if first.Format != second.Format || first.SkipVerify != second.SkipVerify {
		t.Errorf("格式/校验开关未往返：%q/%v → %q/%v", first.Format, first.SkipVerify, second.Format, second.SkipVerify)
	}
}

func TestValidate(t *testing.T) {
	ok := map[string]string{
		"host": "smtp.example.com", "port": "587", "tls_mode": TLSNone,
		"from": "notify@example.com", "to": "ops@example.com",
	}
	cases := []struct {
		name string
		edit func(map[string]string)
		want bool
	}{
		{"最小可用配置", func(m map[string]string) {}, true},
		{"多收件人", func(m map[string]string) { m["to"] = "a@x.com; b@y.com\nc@z.com" }, true},
		{"用户名+密码", func(m map[string]string) { m["username"] = "u@x.com"; m["password"] = "p" }, true},
		{"缺少 host", func(m map[string]string) { delete(m, "host") }, false},
		{"host 带空格", func(m map[string]string) { m["host"] = "smtp x.com" }, false},
		{"粘进来的 host 被归一化", func(m map[string]string) { m["host"] = "SMTP://smtp.x.com:465/" }, true},
		{"端口非法", func(m map[string]string) { m["port"] = "abc" }, false},
		{"端口越界", func(m map[string]string) { m["port"] = "70000" }, false},
		{"加密方式非法", func(m map[string]string) { m["tls_mode"] = "ssl3" }, false},
		{"缺少收件人", func(m map[string]string) { delete(m, "to") }, false},
		{"收件人非法", func(m map[string]string) { m["to"] = "not-an-address" }, false},
		{"抄送非法", func(m map[string]string) { m["cc"] = "x@" }, false},
		{"发件人非法", func(m map[string]string) { m["from"] = "nope" }, false},
		{"有用户名无密码", func(m map[string]string) { m["username"] = "u@x.com" }, false},
		{"有密码无用户名", func(m map[string]string) { m["password"] = "p" }, false},
	}
	s := newSender(nil, ChannelType)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := map[string]string{}
			for k, v := range ok {
				m[k] = v
			}
			c.edit(m)
			if got := s.Validate(m) == nil; got != c.want {
				t.Fatalf("Validate(%v) 通过=%v，期望 %v", m, got, c.want)
			}
		})
	}
}

/* ---------------- 标题与正文 ---------------- */

func TestBuildSubject(t *testing.T) {
	cases := []struct {
		name string
		msg  adapter.Message
		want string
	}{
		{"有标题", adapter.Message{Title: "构建失败", Content: "正文"}, "[prod] 构建失败"},
		{"无标题取首行", adapter.Message{Content: "第一行\n第二行"}, "[prod] 第一行"},
		{"无标题超长首行截断", adapter.Message{Content: strings.Repeat("汉", 40)}, "[prod] " + strings.Repeat("汉", 30) + "…"},
		{"空内容", adapter.Message{}, "[prod] notify-hub 通知"},
		{"标题里的换行被压平", adapter.Message{Title: "a\r\nBcc: evil@x.com"}, "[prod] a Bcc: evil@x.com"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := buildSubject(cfgWithPrefix(), c.msg); got != c.want {
				t.Fatalf("buildSubject = %q，期望 %q", got, c.want)
			}
		})
	}
}

// cfgWithPrefix 避免在表驱动里重复构造配置。
func cfgWithPrefix() Config {
	return ParseConfig(map[string]string{"subject_prefix": "[prod] "})
}

func TestBuildBody(t *testing.T) {
	// 正文不含 title 行：title 已经在 Subject 里，重复一遍很丑。
	text, truncated := buildBody(adapter.Message{Title: "构建失败", Content: "分支 main", Link: "https://ci.example.com/b/1"})
	if truncated {
		t.Error("短正文不应标记截断")
	}
	if text != "分支 main\n\nhttps://ci.example.com/b/1" {
		t.Fatalf("正文 = %q", text)
	}
	if strings.Contains(text, "构建失败") {
		t.Error("正文不应包含 title")
	}

	long := buildLongContent()
	text, truncated = buildBody(adapter.Message{Content: long})
	if !truncated {
		t.Fatal("超长正文应标记截断")
	}
	if n := len([]rune(text)); n > maxChars {
		t.Fatalf("截断后长度 %d 超过上限 %d", n, maxChars)
	}
}

func buildLongContent() string {
	return strings.Repeat("汉", maxChars+100)
}

/* ---------------- 投递 ---------------- */

func TestSend(t *testing.T) {
	f := newFakeSMTP(t)
	s := newSender(nil, ChannelType)
	cfg := baseCfg(t, f)

	res, err := s.Send(context.Background(), cfg, adapter.Message{
		ID:      "msg-1",
		Title:   "构建失败",
		Content: "分支 main 提交 3f2a1b",
		Link:    "https://ci.example.com/b/1",
	})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if res.Truncated {
		t.Error("短正文不应标记截断")
	}
	if !strings.HasPrefix(res.PlatformMsgID, "<") || !strings.HasSuffix(res.PlatformMsgID, ">") {
		t.Errorf("PlatformMsgID 应是 Message-ID 形态，实际 %q", res.PlatformMsgID)
	}

	msgs := f.messages()
	if len(msgs) != 1 {
		t.Fatalf("服务器收到 %d 封邮件，期望 1 封", len(msgs))
	}
	raw := msgs[0]
	for _, want := range []string{
		"From: notify@example.com",
		"To: ops@example.com, oncall@example.com",
		"Subject: " + strings.TrimSpace(mimeEncode("构建失败")),
		"Message-ID: " + res.PlatformMsgID,
		"X-NotifyHub-Message-ID: msg-1",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("报文缺少 %q\n实际报文：\n%s", want, raw)
		}
	}
	if body := decodeBody(t, raw); body != "分支 main 提交 3f2a1b\n\nhttps://ci.example.com/b/1" {
		t.Errorf("正文解码 = %q", body)
	}
}

func TestSendAuth(t *testing.T) {
	f := newFakeSMTP(t)
	f.user, f.pass = "notify@example.com", "auth-code"
	s := newSender(nil, ChannelType)

	cfg := baseCfg(t, f)
	cfg["username"] = f.user
	cfg["password"] = f.pass
	if _, err := s.Send(context.Background(), cfg, adapter.Message{Title: "登录测试", Content: "ok"}); err != nil {
		t.Fatalf("正确凭据应发送成功: %v", err)
	}
	if mechs := f.authMechs(); len(mechs) == 0 || mechs[0] != "PLAIN" {
		t.Errorf("应按服务器公布的机制优先用 PLAIN，实际 %v", mechs)
	}

	cfg["password"] = "wrong"
	_, err := s.Send(context.Background(), cfg, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("错误密码应失败")
	}
	if !errors.Is(err, adapter.ErrConfig) {
		t.Fatalf("认证失败应归为 ErrConfig，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "授权码") {
		t.Errorf("认证失败提示应指向授权码，实际 %q", err.Error())
	}
}

func TestSendAuthLoginMechanism(t *testing.T) {
	f := newFakeSMTP(t)
	f.user, f.pass = "u@example.com", "p"
	f.onlyLogin = true
	s := newSender(nil, ChannelType)

	cfg := baseCfg(t, f)
	cfg["username"] = f.user
	cfg["password"] = f.pass
	if _, err := s.Send(context.Background(), cfg, adapter.Message{Title: "LOGIN", Content: "ok"}); err != nil {
		t.Fatalf("服务器只公布 LOGIN 时应改用 LOGIN: %v", err)
	}
	if mechs := f.authMechs(); len(mechs) != 1 || mechs[0] != "LOGIN" {
		t.Fatalf("认证机制 = %v，期望 [LOGIN]", mechs)
	}
}

func TestSendErrorKinds(t *testing.T) {
	cases := []struct {
		name   string
		apply  func(*fakeSMTP)
		want   error
		expect string
	}{
		{"收件人被拒 550", func(f *fakeSMTP) { f.rcptCode, f.rcptMsg = 550, "5.1.1 No such user" }, adapter.ErrInvalid, "No such user"},
		{"临时故障 451", func(f *fakeSMTP) { f.rcptCode, f.rcptMsg = 451, "4.7.1 Greylisted" }, adapter.ErrRetryable, "Greylisted"},
		{"配额超限 552", func(f *fakeSMTP) { f.dataCode, f.dataMsg = 552, "5.2.2 Mailbox full" }, adapter.ErrContent, "Mailbox full"},
		{"中继被拒 550 relay", func(f *fakeSMTP) {
			f.rcptCode, f.rcptMsg = 550, "5.7.1 Relaying denied. Authenticate first"
		}, adapter.ErrConfig, "Relaying denied"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeSMTP(t)
			c.apply(f)
			s := newSender(nil, ChannelType)
			_, err := s.Send(context.Background(), baseCfg(t, f), adapter.Message{Content: "x"})
			if err == nil {
				t.Fatal("期望发送失败")
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("错误分类 = %v，期望 %v（原文 %v）", err, c.want, err)
			}
			if !strings.Contains(err.Error(), c.expect) {
				t.Errorf("错误信息未带上游原文：%v", err)
			}
		})
	}
}

// 连不上时必须是可重试错误：地址写错但服务端重启后可能恢复。
func TestSendConnRefusedIsRetryable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close() // 立刻释放端口，制造 connection refused

	s := newSender(nil, ChannelType)
	_, err = s.Send(context.Background(), map[string]string{
		"host": host, "port": port, "tls_mode": TLSNone,
		"from": "a@example.com", "to": "b@example.com",
	}, adapter.Message{Content: "x"})
	if err == nil {
		t.Fatal("端口无人监听时应失败")
	}
	if !errors.Is(err, adapter.ErrRetryable) {
		t.Fatalf("连接失败应可重试，实际 %v", err)
	}
}

func TestClassifyCode(t *testing.T) {
	cases := []struct {
		code int
		want error
	}{
		{421, adapter.ErrRetryable},
		{450, adapter.ErrRetryable},
		{451, adapter.ErrRetryable},
		{535, adapter.ErrConfig},
		{530, adapter.ErrConfig},
		{552, adapter.ErrContent},
		{554, adapter.ErrContent},
		{550, adapter.ErrInvalid},
		{553, adapter.ErrInvalid},
	}
	for _, c := range cases {
		ae := classifyCode(c.code, "5.1.1 rejected")
		if !errors.Is(ae.Kind, c.want) {
			t.Errorf("code %d 分类 = %v，期望 %v", c.code, ae.Kind, c.want)
		}
	}
}

func TestProbe(t *testing.T) {
	f := newFakeSMTP(t)
	f.user, f.pass = "u@example.com", "p"
	c := ParseConfig(map[string]string{
		"host": firstOf(f.hostPort()), "port": secondOf(f.hostPort()),
		"tls_mode": TLSNone, "username": f.user, "password": f.pass,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	latency, err := probeSession(ctx, c)
	if err != nil {
		t.Fatalf("探测失败: %v", err)
	}
	if latency <= 0 {
		t.Errorf("耗时 = %v", latency)
	}
	if len(f.messages()) != 0 {
		t.Error("探测不应发送任何邮件")
	}
}

func TestProbeStartTLSRequired(t *testing.T) {
	// 假服务器不公布 STARTTLS：应给出「改用 ssl/none」的明确提示，而不是含糊的连接失败。
	f := newFakeSMTP(t)
	c := ParseConfig(map[string]string{
		"host": firstOf(f.hostPort()), "port": secondOf(f.hostPort()),
		"tls_mode": TLSStartTLS,
	})
	_, err := probeSession(context.Background(), c)
	if err == nil {
		t.Fatal("服务器不支持 STARTTLS 时应失败")
	}
	if !errors.Is(err, adapter.ErrConfig) {
		t.Fatalf("应归为 ErrConfig，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("提示应提到 STARTTLS：%v", err)
	}
}

/* ---------------- 报文构建 ---------------- */

func TestMessageHTML(t *testing.T) {
	out := outbound{
		From:    mustAddr(t, "notify@example.com"),
		To:      []*mail.Address{mustAddr(t, "ops@example.com")},
		Subject: "标题",
		Text:    "第一行\n第二行",
		HTML:    renderHTML("<script>alert(1)</script>", "javascript:alert(1)"),
	}
	raw, _ := out.bytes()
	s := string(raw)
	if !strings.Contains(s, "multipart/alternative") {
		t.Fatal("HTML 模式应为 multipart/alternative")
	}
	if strings.Contains(s, "<script>") {
		t.Error("HTML 正文未转义脚本：存在注入风险")
	}
	if strings.Contains(s, `href="javascript:`) {
		t.Error("非 http(s) 链接不应变成可点击的 href")
	}
}

func TestEncodeSubjectFolding(t *testing.T) {
	// 长中文标题必须折行，且每行不超过 76 字符（RFC 2045）。
	s := encodeSubject(strings.Repeat("告警", 40))
	for i, line := range strings.Split(s, "\r\n") {
		if len(line) > 76 {
			t.Fatalf("第 %d 行长度 %d 超过 76：%q", i, len(line), line)
		}
	}
}

/* ---------------- 辅助 ---------------- */

func firstOf(host, _ string) string  { return host }
func secondOf(_, port string) string { return port }

func decodeBody(t *testing.T, raw string) string {
	t.Helper()
	parts := strings.SplitN(raw, "\r\n\r\n", 2)
	if len(parts) != 2 {
		t.Fatalf("报文缺少头/正文分隔：\n%s", raw)
	}
	body := strings.NewReplacer("\r\n", "", "\n", "", " ", "").Replace(parts[1])
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("正文不是合法 base64: %v", err)
	}
	return string(decoded)
}

func mimeEncode(s string) string { return encodeSubject(s) }

func mustAddr(t *testing.T, addr string) *mail.Address {
	t.Helper()
	a, err := mail.ParseAddress(addr)
	if err != nil {
		t.Fatalf("解析地址失败: %v", err)
	}
	return a
}
