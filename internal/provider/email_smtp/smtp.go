package email_smtp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/adapter"
)

const (
	// 连接与握手 10s：DNS/建连/证书链握手在弱网下也不该拖更久。
	connectTimeout = 10 * time.Second
	// 单次投递 20s：DATA 阶段要把整封邮件推上去（含 base64 膨胀），比建连宽松。
	sendTimeout = 20 * time.Second
)

// session 是一次 SMTP 会话：底层连接与 smtp.Client 一起持有，
// 目的是能给阻塞读写设 deadline（net/smtp 本身不认 context）。
type session struct {
	conn net.Conn
	cl   *smtp.Client
}

func (s *session) close() {
	// Quit 失败不影响已提交的邮件；底层连接随后统一关闭。
	_ = s.cl.Quit()
	_ = s.conn.Close()
}

// setDeadline 把 conn 的读写超时收敛到「固定上限」与「ctx 剩余时间」的较小值。
func (s *session) setDeadline(ctx context.Context, d time.Duration) {
	t := time.Now().Add(d)
	if dl, ok := ctx.Deadline(); ok && dl.Before(t) {
		t = dl
	}
	_ = s.conn.SetDeadline(t)
}

// openSession 建连 → (可选) STARTTLS → (可选) 认证。
// 所有失败都归一成 *adapter.Error，调用方不用再判断错误来源。
func openSession(ctx context.Context, c Config) (*session, error) {
	conn, err := dial(ctx, c)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return nil, transportError(ctx, err)
	}
	s := &session{conn: conn, cl: cl}
	s.setDeadline(ctx, connectTimeout)

	if c.TLSMode == TLSStartTLS {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			s.close()
			return nil, adapter.NewError(adapter.ErrConfig, 0, "no_starttls",
				fmt.Sprintf("%s:%d 未提供 STARTTLS，请把加密方式改为 ssl（465）或 none（仅内网中继）", c.Host, c.Port))
		}
		if err := cl.StartTLS(tlsConfig(c)); err != nil {
			s.close()
			return nil, transportError(ctx, err)
		}
	}

	if c.Username != "" {
		if err := authSession(s, c); err != nil {
			s.close()
			return nil, err
		}
	}
	return s, nil
}

// dial 建立 TCP 连接；ssl 模式下立即完成 TLS 握手（隐式 TLS，465 端口）。
func dial(ctx context.Context, c Config) (net.Conn, error) {
	d := &net.Dialer{Timeout: connectTimeout}
	conn, err := d.DialContext(ctx, "tcp", c.Addr())
	if err != nil {
		return nil, err
	}
	if c.TLSMode != TLSSSL {
		return conn, nil
	}
	tc := tls.Client(conn, tlsConfig(c))
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(connectTimeout))
	}
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return tc, nil
}

func tlsConfig(c Config) *tls.Config {
	return &tls.Config{
		ServerName: c.Host,
		// 自建/内部 SMTP 常用自签证书，允许显式跳过校验；
		// 默认 false，公网邮箱一律走完整校验。
		InsecureSkipVerify: c.SkipVerify,
		MinVersion:         tls.VersionTLS12,
	}
}

// authSession 按服务器公布的机制选一种认证方式：优先 PLAIN，其次 LOGIN。
// 标准库的 smtp.PlainAuth 在非 TLS 连接上会直接拒绝，这里用自己的实现，
// 让「内网明文中继 + 账号密码」这种真实存在的情况也能工作。
//
// 不做「PLAIN 失败再试 LOGIN」：标准库在认证失败时会主动 QUIT 关闭连接，
// 继续换机制只会在已关闭的连接上失败，错误信息反而更含糊。
func authSession(s *session, c Config) error {
	mech := "PLAIN"
	if ok, advertised := s.cl.Extension("AUTH"); ok {
		mechs := strings.ToUpper(advertised)
		switch {
		case strings.Contains(mechs, "PLAIN"):
			mech = "PLAIN"
		case strings.Contains(mechs, "LOGIN"):
			mech = "LOGIN"
		}
	}
	if err := s.cl.Auth(&smtpAuth{user: c.Username, pass: c.Password, mech: mech}); err != nil {
		ae := classify(err)
		if errors.Is(ae.Kind, adapter.ErrConfig) {
			ae.Msg = "认证失败：账号或密码/授权码不正确（QQ、163 等邮箱需使用「授权码」而非登录密码）。上游原文：" + ae.Msg
		}
		return ae
	}
	return nil
}

// smtpAuth 实现 smtp.Auth，支持 PLAIN 与 LOGIN 两种机制。
type smtpAuth struct {
	user string
	pass string
	mech string
	step int
}

func (a *smtpAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	if strings.EqualFold(a.mech, "LOGIN") {
		// LOGIN 没有初始响应：先发 AUTH LOGIN，再依次回用户名、密码。
		return "LOGIN", nil, nil
	}
	// PLAIN 的初始响应：\0user\0pass
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (a *smtpAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	if a.step == 1 {
		return []byte(a.user), nil
	}
	return []byte(a.pass), nil
}

// sendMessage 是一次完整的投递：MAIL FROM → RCPT TO… → DATA。
// 返回值是本端生成的 Message-ID（落库为 platform_msg_id）。
func sendMessage(ctx context.Context, c Config, msg outbound, rcpts []string) (string, error) {
	raw, id := msg.bytes()

	s, err := openSession(ctx, c)
	if err != nil {
		return "", err
	}
	defer s.close()
	s.setDeadline(ctx, sendTimeout)

	if err := s.cl.Mail(msg.From.Address); err != nil {
		return "", transportError(ctx, err)
	}
	for _, rcpt := range rcpts {
		if err := s.cl.Rcpt(rcpt); err != nil {
			return "", transportError(ctx, err)
		}
	}
	w, err := s.cl.Data()
	if err != nil {
		return "", transportError(ctx, err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return "", transportError(ctx, err)
	}
	// Close 才把 "." 发出去并等 250 —— 唯一的「已受理」确认点。
	if err := w.Close(); err != nil {
		return "", transportError(ctx, err)
	}
	return id, nil
}

// probeSession 只验证「连得上、握手成功、能登录」，不发信。
func probeSession(ctx context.Context, c Config) (time.Duration, error) {
	start := time.Now()
	s, err := openSession(ctx, c)
	if err != nil {
		return 0, err
	}
	defer s.close()
	s.setDeadline(ctx, connectTimeout)
	if err := s.cl.Noop(); err != nil {
		return 0, transportError(ctx, err)
	}
	return time.Since(start), nil
}

// --- 错误归一 ---

// transportError 把网络层/协议层错误折成 *adapter.Error：
// 超时与 4xx 可重试，认证类 5xx 是配置问题，其余 5xx 视为目标或内容被拒。
func transportError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var ae *adapter.Error
	if errors.As(err, &ae) {
		return ae
	}
	if ctx.Err() != nil {
		return adapter.NewError(adapter.ErrRetryable, 0, "timeout", "SMTP 交互超时："+ctx.Err().Error())
	}
	var te *textproto.Error
	if errors.As(err, &te) {
		return classifyCode(te.Code, te.Msg)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return adapter.NewError(adapter.ErrRetryable, 0, "timeout", "SMTP 交互超时："+err.Error())
	}
	// 走到这里通常是 TLS 握手/证书校验失败（域名与证书不匹配、自签证书）：
	// 重试不会变好，直接提示改配置。
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return adapter.NewError(adapter.ErrConfig, 0, "tls",
			"TLS 证书校验失败："+err.Error()+"；自建服务器可勾选「跳过证书校验」")
	}
	if isConnError(err) {
		return adapter.NewError(adapter.ErrRetryable, 0, "network", "无法连接 SMTP 服务器："+err.Error())
	}
	return classify(err)
}

func isConnError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

// classify 兜底分类：没有状态码的错误按「是否认得出是认证问题」判断。
func classify(err error) *adapter.Error {
	if err == nil {
		return nil
	}
	var ae *adapter.Error
	if errors.As(err, &ae) {
		return ae
	}
	var te *textproto.Error
	if errors.As(err, &te) {
		return classifyCode(te.Code, te.Msg)
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "auth") || strings.Contains(msg, "535") || strings.Contains(msg, "credentials") {
		return adapter.NewError(adapter.ErrConfig, 0, "auth_failed", err.Error())
	}
	return adapter.NewError(adapter.ErrRetryable, 0, "smtp", err.Error())
}

// classifyCode 是 SMTP 应答码到错误分类的唯一映射（单测直接覆盖它）。
func classifyCode(code int, msg string) *adapter.Error {
	msg = strings.TrimSpace(msg)
	switch {
	case code >= 400 && code < 500:
		// 4xx 是临时故障：邮箱忙、连接数超限、灰名单，等一下再来。
		ae := adapter.NewError(adapter.ErrRetryable, 0, strconv.Itoa(code), msg)
		if code == 421 || code == 450 || code == 451 || code == 452 {
			ae.RetryAfter = 30 * time.Second
		}
		return ae
	case code >= 500:
		lower := strings.ToLower(msg)
		switch code {
		case 530, 534, 535, 538:
			return adapter.NewError(adapter.ErrConfig, 0, strconv.Itoa(code), msg)
		case 552:
			// 超过服务商配额/单封上限：内容问题，重试无用。
			return adapter.NewError(adapter.ErrContent, 0, strconv.Itoa(code), msg)
		}
		for _, kw := range []string{
			"authentication", "credentials", "relay access denied",
			"not permitted to relay", "authenticate first", "5.7.0",
		} {
			if strings.Contains(lower, kw) {
				return adapter.NewError(adapter.ErrConfig, 0, strconv.Itoa(code), msg)
			}
		}
		if code == 554 {
			// 554 常被判为垃圾邮件（内容/信誉问题），换收件人也未必好转，
			// 但重试同样无意义，归为内容拒绝更能指向根因。
			return adapter.NewError(adapter.ErrContent, 0, strconv.Itoa(code), msg)
		}
		return adapter.NewError(adapter.ErrInvalid, 0, strconv.Itoa(code), msg)
	}
	return adapter.NewError(adapter.ErrRetryable, 0, strconv.Itoa(code), msg)
}
