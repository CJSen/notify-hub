package email_smtp

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// outbound 是一封待发送邮件的全部内容，转成 RFC 5322 报文由 bytes() 完成。
type outbound struct {
	From    *mail.Address
	To      []*mail.Address
	Cc      []*mail.Address
	Subject string
	Text    string // 纯文本正文（必填）
	HTML    string // 非空时与 Text 组成 multipart/alternative
	TraceID string // 对应 adapter.Message.ID，仅作追溯，不参与去重
	Date    time.Time
}

// bytes 渲染完整报文，同时返回 Message-ID（落库为 deliveries.platform_msg_id）。
func (o outbound) bytes() ([]byte, string) {
	id := newMessageID(o.From.Address)
	date := o.Date
	if date.IsZero() {
		date = time.Now()
	}

	var b bytes.Buffer
	writeHeader(&b, "From", formatAddr(o.From))
	writeHeader(&b, "To", joinAddrs(o.To))
	if len(o.Cc) > 0 {
		writeHeader(&b, "Cc", joinAddrs(o.Cc))
	}
	writeHeader(&b, "Subject", encodeSubject(o.Subject))
	writeHeader(&b, "Date", date.Format(time.RFC1123Z))
	writeHeader(&b, "Message-ID", id)
	writeHeader(&b, "MIME-Version", "1.0")
	// 便于在收件箱里按 notify-hub 的 message id 检索/对账；
	// 重投同一条消息时该头不变，人工排查重复投递时很直接。
	if o.TraceID != "" {
		writeHeader(&b, "X-NotifyHub-Message-ID", sanitizeHeader(o.TraceID))
	}

	if o.HTML == "" {
		writeHeader(&b, "Content-Type", "text/plain; charset=UTF-8")
		writeHeader(&b, "Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		b.WriteString(wrapBase64(o.Text))
	} else {
		boundary := newBoundary()
		writeHeader(&b, "Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
		writeHeader(&b, "Content-Transfer-Encoding", "8bit")
		b.WriteString("\r\n")
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		b.WriteString(wrapBase64(o.Text))
		b.WriteString("\r\n--" + boundary + "\r\n")
		b.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		b.WriteString(wrapBase64(o.HTML))
		b.WriteString("\r\n--" + boundary + "--\r\n")
	}
	return b.Bytes(), id
}

func writeHeader(b *bytes.Buffer, name, value string) {
	// 值里的 CR/LF 一律压平：Subject 来自 title、From 来自显示名，
	// 两者都是外部输入，不经处理就是邮件头注入。
	b.WriteString(name)
	b.WriteString(": ")
	b.WriteString(sanitizeHeader(value))
	b.WriteString("\r\n")
}

func joinAddrs(list []*mail.Address) string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		if a != nil {
			out = append(out, formatAddr(a))
		}
	}
	return strings.Join(out, ", ")
}

// formatAddr 只在有显示名时才写成 `名字 <地址>`。
// 没有显示名时直接写地址：mail.Address.String() 会补成 `<a@b>`，
// 虽然合法，但日志与人工核对时多一层噪音。
// 显示名交给 String() 做 RFC 2047 编码与必要的引号包裹。
func formatAddr(a *mail.Address) string {
	if a == nil {
		return ""
	}
	if strings.TrimSpace(a.Name) == "" {
		return a.Address
	}
	return a.String()
}

// encodeSubject 做 RFC 2047 编码并按行折叠。
// 纯 ASCII 直接返回；非 ASCII 按 rune 切段，每段单独成一个 encoded-word
// （段内原文 ≤39 字节 → base64 52 字符 + 包装 12 字符 = 64，稳在 76 字符以内）。
func encodeSubject(s string) string {
	s = sanitizeHeader(s)
	if s == "" {
		return ""
	}
	if isASCII(s) {
		return s
	}
	const chunkBytes = 39
	var words []string
	var buf []byte
	for _, r := range s {
		enc := []byte(string(r))
		if len(buf)+len(enc) > chunkBytes && len(buf) > 0 {
			words = append(words, mime.BEncoding.Encode("UTF-8", string(buf)))
			buf = buf[:0]
		}
		buf = append(buf, enc...)
	}
	if len(buf) > 0 {
		words = append(words, mime.BEncoding.Encode("UTF-8", string(buf)))
	}
	// 折行用 CRLF + 单个空格：续行以空白开头即视为同一头字段。
	return strings.Join(words, "\r\n ")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// wrapBase64 按 76 字符折行（RFC 2045 要求 base64 行不超过 76）。
func wrapBase64(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var b strings.Builder
	for len(enc) > 76 {
		b.WriteString(enc[:76])
		b.WriteString("\r\n")
		enc = enc[76:]
	}
	if enc != "" {
		b.WriteString(enc)
		b.WriteString("\r\n")
	}
	return b.String()
}

// renderHTML 把纯文本正文转成最小可用的 HTML：保留换行、链接可点、不解析任何标记
// （BR-04-06：禁止自动加粗/自动转换，这里同样不把 **x** 变成 <b>）。
func renderHTML(text, link string) string {
	var b strings.Builder
	b.WriteString(`<div style="font:14px/1.65 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,'PingFang SC','Microsoft YaHei',sans-serif;color:#1f2328">`)
	b.WriteString(`<div style="white-space:pre-wrap;word-break:break-word">`)
	b.WriteString(html.EscapeString(text))
	b.WriteString(`</div>`)
	if link != "" {
		if safe := safeLink(link); safe != "" {
			b.WriteString(`<p style="margin:14px 0 0"><a href="` + html.EscapeString(safe) + `" style="color:#2563eb;word-break:break-all">` + html.EscapeString(link) + `</a></p>`)
		} else {
			b.WriteString(`<p style="margin:14px 0 0;color:#57606a">` + html.EscapeString(link) + `</p>`)
		}
	}
	b.WriteString(`<p style="margin:18px 0 0;color:#8b949e;font-size:12px">由 notify-hub 发送</p>`)
	b.WriteString(`</div>`)
	return b.String()
}

// safeLink 只允许 http/https，避免把 javascript: / data: 变成可点击链接。
func safeLink(link string) string {
	l := strings.ToLower(strings.TrimSpace(link))
	if strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
		return strings.TrimSpace(link)
	}
	return ""
}

func newMessageID(from string) string {
	domain := "notify-hub.local"
	if i := strings.LastIndex(from, "@"); i >= 0 && i < len(from)-1 {
		domain = from[i+1:]
	}
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), randomHex(6), domain)
}

func newBoundary() string {
	return "nh-" + randomHex(10)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// 随机源不可用时退化成时间戳，boundary 冲突概率仍然极低。
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
