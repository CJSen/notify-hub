package adapter

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Message 为已组装、待截断的纯文本消息（FR-07）。
type Message struct {
	// ID 是这条消息在 notify-hub 内的唯一标识（message 记录主键）。
	//
	// 用途只有一个：需要幂等的平台用它派生去重键。引擎在「超时但上游可能已成功」
	// 时会重试同一条消息，恢复流程（进程重启后补投）也会重发同一条消息 —— 两者
	// 拿到的是同一个 ID，平台侧据此只成功一条，避免用户收到重复通知。
	//
	// 直接手工构造 Message（通道自测、单元测试）时可以留空，表示「不需要去重」。
	ID      string
	Title   string
	Content string
	Link    string
}

type Result struct {
	PlatformMsgID string
	Truncated     bool
}

// Rate 平台频控上限（用于推导本地令牌桶，BR-07-07）。
type Rate struct {
	PerMinute float64
}

// Sender 是所有通道适配器必须实现的接口（BR-07-06：新增通道只注册，不改引擎）。
type Sender interface {
	Type() string
	Validate(cfg map[string]string) error
	MaxChars() int
	Rate() Rate
	// RateKey 决定令牌桶的分桶维度（QQ 按 target_id 分桶，见 8.1）。
	RateKey(cfg map[string]string) string
	Send(ctx context.Context, cfg map[string]string, msg Message) (Result, error)
}

// 错误分类：供重试判定（FR-05）。
var (
	ErrRetryable = errors.New("retryable") // 5xx / 超时 / 429
	ErrConfig    = errors.New("config")    // 401 / 403 / 密钥无效
	ErrInvalid   = errors.New("invalid")   // 400 / 404 / 目标不存在
	ErrContent   = errors.New("content")   // 内容被拒
)

// Error 携带平台原始状态，落库为 error_code / error_msg（BR-07-03）。
type Error struct {
	Kind       error
	HTTPStatus int
	Code       string
	Msg        string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: %s (code=%s, http=%d)", e.Kind, e.Msg, e.Code, e.HTTPStatus)
	}
	return fmt.Sprintf("%s: %s (http=%d)", e.Kind, e.Msg, e.HTTPStatus)
}

func (e *Error) Unwrap() error { return e.Kind }

func NewError(kind error, status int, code, msg string) *Error {
	return &Error{Kind: kind, HTTPStatus: status, Code: code, Msg: msg}
}

// ErrorCode 归一化为 deliveries.error_code 的取值集合。
func ErrorCode(err error) string {
	var ae *Error
	if errors.As(err, &ae) {
		switch {
		case errors.Is(ae.Kind, ErrConfig):
			return "config_error"
		case errors.Is(ae.Kind, ErrInvalid):
			return "invalid_target"
		case errors.Is(ae.Kind, ErrContent):
			return "content_rejected"
		case errors.Is(ae.Kind, ErrRetryable):
			if ae.HTTPStatus == 429 {
				return "rate_limited"
			}
			return "timeout"
		}
	}
	if errors.Is(err, ErrConfig) {
		return "config_error"
	}
	if errors.Is(err, ErrInvalid) {
		return "invalid_target"
	}
	if errors.Is(err, ErrContent) {
		return "content_rejected"
	}
	if errors.Is(err, ErrRetryable) {
		return "timeout"
	}
	return "internal"
}

func RetryAfterOf(err error) time.Duration {
	var ae *Error
	if errors.As(err, &ae) {
		return ae.RetryAfter
	}
	return 0
}

// BuildText 内容组装（FR-04）。
func BuildText(m Message) string {
	var b strings.Builder
	if m.Title != "" {
		b.WriteString("【")
		b.WriteString(m.Title)
		b.WriteString("】\n")
	}
	b.WriteString(m.Content)
	if m.Link != "" {
		b.WriteString("\n\n")
		b.WriteString(m.Link)
	}
	return b.String()
}

// Truncate 按 rune 边界截断（BR-04-02/03）。
func Truncate(s string, max int, hasLink bool) (string, bool) {
	if max <= 0 {
		return s, false
	}
	r := []rune(s)
	if len(r) <= max {
		return s, false
	}
	suffix := "…（内容已截断）"
	if hasLink {
		suffix = "…"
	}
	// 给提示留出空间，保证结果不超上限
	keep := max - len([]rune(suffix))
	if keep < 0 {
		keep = 0
	}
	return string(r[:keep]) + suffix, true
}

// --- registry ---

type Registry struct {
	m map[string]Sender
}

func NewRegistry() *Registry { return &Registry{m: map[string]Sender{}} }

func (r *Registry) Register(s Sender) { r.m[s.Type()] = s }

func (r *Registry) Get(typ string) (Sender, bool) {
	s, ok := r.m[typ]
	return s, ok
}

func (r *Registry) Types() []string {
	out := make([]string, 0, len(r.m))
	for k := range r.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
