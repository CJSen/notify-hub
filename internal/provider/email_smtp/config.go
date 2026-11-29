package email_smtp

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
)

// 通道常量（落库值，改动影响已有数据，勿随意修改）。
const (
	// ChannelType 是 channels.type 的取值。
	ChannelType = "email_smtp"

	// maxChars 是正文上限。PRD 8.7 给的是「正文建议 ≤ 100KB」，这里按 rune 取
	// 30000（纯中文约 90KB UTF-8），既守住建议值又不会在截断时误伤长邮件。
	maxChars = 30000
	// ratePM 是本地令牌桶速率：SMTP 无明确平台上限，取 10 条/分，
	// 避免被邮件服务商判定为垃圾邮件源（PRD 限流表）。
	ratePM = 10.0
	// maxRecipients 限制单封邮件的收件人数量，防止一次误填把域名拉黑。
	maxRecipients = 20
)

// TLS 连接方式。starttls 是主流（587 端口），ssl 是隐式 TLS（465 端口）。
const (
	TLSStartTLS = "starttls"
	TLSSSL      = "ssl"
	TLSNone     = "none"
)

// 正文格式：text 走单段 text/plain（PRD 默认），html 走 multipart/alternative。
const (
	FormatText = "text"
	FormatHTML = "html"
)

// 默认端口按加密方式推导，与各主流邮箱一致。
const (
	portSSL      = 465
	portStartTLS = 587
	portPlain    = 25
)

// Config 是邮件通道配置的类型化视图。
// 持久化仍是通用的 map[string]string（加密后存 channels.config_enc）。
type Config struct {
	Host          string // SMTP 服务器，如 smtp.qq.com
	Port          int    // 端口，0 表示按加密方式取默认值
	Username      string // 登录账号；多数邮箱就是完整地址
	Password      string // 密码 / 授权码（敏感）
	From          string // 发件人地址
	FromName      string // 发件人显示名
	To            []string
	Cc            []string
	TLSMode       string // starttls / ssl / none
	SubjectPrefix string // Subject 前缀，如 "[prod] "
	Format        string // text / html
	SkipVerify    bool   // 跳过证书校验（自建服务器自签证书时用）
}

// SecretKeys 返回本插件的密钥键，实现 contract.SecretFieldsProvider。
// password 已命中 internal/mask 的内置规则，这里显式声明一次：
// 既是文档，也让改名/改名遗漏时能在测试里被发现。
func SecretKeys() []string { return []string{"password"} }

// ParseConfig 解析通道配置；缺失字段留空交给 Validate 报错，不在这里 panic。
func ParseConfig(m map[string]string) Config {
	host, hostPort := normalizeHost(m["host"])
	c := Config{
		Host:          host,
		Username:      strings.TrimSpace(m["username"]),
		Password:      strings.TrimSpace(m["password"]),
		FromName:      strings.TrimSpace(sanitizeHeader(m["from_name"])),
		SubjectPrefix: sanitizeHeader(m["subject_prefix"]),
		SkipVerify:    parseBool(m["tls_skip_verify"]),
	}
	c.TLSMode = normalizeTLS(m["tls_mode"])
	c.Format = normalizeFormat(m["format"])

	// 端口优先级：port 字段 > host 里带的端口 > 按加密方式取默认值。
	c.Port = parsePort(m["port"])
	if c.Port == 0 {
		c.Port = hostPort
	}
	if c.Port == 0 {
		c.Port = defaultPort(c.TLSMode)
	}

	c.From = strings.TrimSpace(m["from"])
	// 常见约定：登录账号就是发件地址。只有当账号本身像个邮箱时才回落，
	// 免得把 "apikey" 这类用户名误当发件人。
	if c.From == "" && strings.Contains(c.Username, "@") {
		c.From = c.Username
	}
	c.To = splitAddresses(m["to"])
	c.Cc = splitAddresses(m["cc"])
	return c
}

// Defaults 是本 Provider 的配置默认值：只补齐缺省项，不覆盖用户输入。
func Defaults() map[string]string {
	return map[string]string{
		"tls_mode": TLSStartTLS,
		"format":   FormatText,
	}
}

// Validate 做发送前必须成立的形态校验；可达性交给 /probe 与一次真实投递。
// 注意：admin 更新通道时校验的是「旧配置 + 新表单」合并后的结果，
// 因此密码留空不会误报——库里那份仍在。
func Validate(c Config) error {
	if err := validateTransport(c); err != nil {
		return err
	}
	if _, err := c.fromAddress(); err != nil {
		return err
	}
	if len(c.To) == 0 {
		return errors.New("缺少必填参数 to（收件人，多个用逗号分隔）")
	}
	if len(c.To) > maxRecipients {
		return fmt.Errorf("收件人最多 %d 个（当前 %d 个）", maxRecipients, len(c.To))
	}
	for _, a := range c.To {
		if _, err := mail.ParseAddress(a); err != nil {
			return fmt.Errorf("收件人 %q 不是合法邮箱地址", a)
		}
	}
	if len(c.Cc) > maxRecipients {
		return fmt.Errorf("抄送最多 %d 个（当前 %d 个）", maxRecipients, len(c.Cc))
	}
	for _, a := range c.Cc {
		if _, err := mail.ParseAddress(a); err != nil {
			return fmt.Errorf("抄送地址 %q 不是合法邮箱地址", a)
		}
	}
	// 没有 From 但账号是邮箱时 ParseConfig 已回落；走到这里说明两者都不合法。
	if c.From == "" {
		return errors.New("缺少必填参数 from（发件人地址）")
	}
	return nil
}

// validateTransport 只校验「能不能连上服务器」相关的字段，
// /probe 只需这些就能给出结论，不强制填收件人。
func validateTransport(c Config) error {
	if c.Host == "" {
		return errors.New("缺少必填参数 host（SMTP 服务器地址）")
	}
	if strings.ContainsAny(c.Host, " \t/") {
		return errors.New("host 只填域名或 IP，不要带协议头与路径（如 smtp.qq.com）")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return errors.New("port 需为 1–65535 的数字")
	}
	switch c.TLSMode {
	case TLSStartTLS, TLSSSL, TLSNone:
	default:
		return fmt.Errorf("tls_mode 只能是 %s / %s / %s（当前 %q）", TLSStartTLS, TLSSSL, TLSNone, c.TLSMode)
	}
	if c.Username != "" && c.Password == "" {
		return errors.New("已填写用户名，请同时填写密码或授权码")
	}
	if c.Username == "" && c.Password != "" {
		return errors.New("已填写密码，请同时填写用户名")
	}
	return nil
}

// raw 把已解析的配置反向序列化成持久化键值。
// 管理接口把表单交出后必须走它再调 Sender：表单里密码可能留空（编辑态由库里补齐），
// 直接用原始表单会丢掉补齐后的密码，试发就会以「缺少密码」失败。
func (c Config) raw() map[string]string {
	return map[string]string{
		"host":            c.Host,
		"port":            strconv.Itoa(c.Port),
		"username":        c.Username,
		"password":        c.Password,
		"from":            c.From,
		"from_name":       c.FromName,
		"to":              strings.Join(c.To, ", "),
		"cc":              strings.Join(c.Cc, ", "),
		"tls_mode":        c.TLSMode,
		"subject_prefix":  c.SubjectPrefix,
		"format":          c.Format,
		"tls_skip_verify": boolString(c.SkipVerify),
	}
}

// Addr 返回 host:port，IPv6 由 JoinHostPort 自动加方括号。
func (c Config) Addr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// fromAddress 返回已解析的发件人（含显示名），非法时给出可读错误。
func (c Config) fromAddress() (*mail.Address, error) {
	if c.From == "" {
		return nil, errors.New("缺少必填参数 from（发件人地址）")
	}
	addr, err := mail.ParseAddress(c.From)
	if err != nil {
		return nil, fmt.Errorf("发件人 %q 不是合法邮箱地址", c.From)
	}
	if c.FromName != "" {
		addr.Name = c.FromName
	}
	return addr, nil
}

// rcptAddrs 返回收件人 + 抄送人的裸地址，供 SMTP RCPT TO 使用。
func (c Config) rcptAddrs() ([]string, error) {
	out := make([]string, 0, len(c.To)+len(c.Cc))
	for _, raw := range append(append([]string{}, c.To...), c.Cc...) {
		addr, err := mail.ParseAddress(raw)
		if err != nil {
			return nil, fmt.Errorf("收件人 %q 不是合法邮箱地址", raw)
		}
		out = append(out, addr.Address)
	}
	return out, nil
}

// RateKey 按「服务器 + 发件人」分桶：同一账号共享配额，不同账号互不影响。
func (c Config) RateKey() string {
	return c.Addr() + "|" + strings.ToLower(c.From)
}

// --- 解析辅助 ---

// normalizeHost 容错几种常见粘贴形态：smtp://smtp.qq.com/、SMTPS://…、smtp.qq.com:465。
// 返回归一化后的主机名；若原串里带了端口，一并带出（显式 port 字段优先）。
func normalizeHost(v string) (host string, port int) {
	h := strings.TrimSpace(v)
	lower := strings.ToLower(h)
	for _, p := range []string{"smtps://", "smtp://"} {
		if strings.HasPrefix(lower, p) {
			h = h[len(p):]
			break
		}
	}
	h = strings.TrimSpace(strings.TrimRight(h, "/"))
	// 剥掉尾部的 :端口（IPv6 字面量里的冒号在方括号内，不能用 LastIndex 判空）
	if i := strings.LastIndex(h, ":"); i > 0 && !strings.Contains(h[i+1:], "]") {
		if n, err := strconv.Atoi(h[i+1:]); err == nil {
			return strings.TrimSpace(h[:i]), n
		}
		h = h[:i]
	}
	return strings.TrimSpace(h), 0
}

func parsePort(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1 // 非法值交给 Validate 报错，不静默回落成默认端口
	}
	return n
}

// normalizeTLS 把常见写法收敛到三个取值；无法识别时保留原文供 Validate 报错。
func normalizeTLS(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "starttls", "tls", "auto", "587":
		return TLSStartTLS
	case "ssl", "smtps", "implicit", "465":
		return TLSSSL
	case "none", "plain", "plaintext", "25":
		return TLSNone
	default:
		return strings.ToLower(strings.TrimSpace(v))
	}
}

func normalizeFormat(v string) string {
	if strings.ToLower(strings.TrimSpace(v)) == FormatHTML {
		return FormatHTML
	}
	return FormatText
}

func defaultPort(tlsMode string) int {
	switch tlsMode {
	case TLSSSL:
		return portSSL
	case TLSNone:
		return portPlain
	default:
		return portStartTLS
	}
}

// splitAddresses 同时接受逗号、分号、空格与换行分隔，方便从收件人列表直接粘贴。
func splitAddresses(v string) []string {
	fields := strings.FieldsFunc(v, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', '\n', '\r', '\t', ' ':
			return true
		}
		return false
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// sanitizeHeader 把 CR/LF 压成空格，防止标题/显示名里夹带换行造成邮件头注入。
// 不做 TrimSpace：subject_prefix 常以空格结尾（"[prod] "），去掉就粘成一坨。
func sanitizeHeader(v string) string {
	return strings.TrimRight(strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(v), "\r\n")
}
