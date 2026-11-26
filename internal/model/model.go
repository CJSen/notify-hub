package model

import "time"

// 通道类型
const (
	TypeQQBot = "qq_bot"
)

// 消息 kind
const (
	KindNotify      = "notify"
	KindManualRetry = "manual_retry"
	KindProbe       = "probe"
	KindSuppressed  = "suppressed"
)

// 消息状态（9.2）
const (
	StatusPending           = "pending"
	StatusDelivering        = "delivering"
	StatusSucceeded         = "succeeded"
	StatusPartialFailed     = "partial_failed"
	StatusFailed            = "failed"
	StatusFallbackSucceeded = "fallback_succeeded"
	StatusRejected          = "rejected"
)

// 投递状态（9.3）
const (
	DeliverySuccess = "success"
	DeliveryFailed  = "failed"
	DeliverySkipped = "skipped"
)

// 阶段
const (
	PhasePrimary  = "primary"
	PhaseFallback = "fallback"
)

// 错误归一码（deliveries.error_code）
const (
	ErrCodeConfigError   = "config_error"
	ErrCodeInvalidTarget = "invalid_target"
	ErrCodeRateLimited   = "rate_limited"
	ErrCodeThrottled     = "throttled_local"
	ErrCodeBudget        = "budget_exhausted"
	ErrCodeTimeout       = "timeout"
	ErrCodeContent       = "content_rejected"
	ErrCodeInternal      = "internal"
)

type Channel struct {
	ID              string
	Name            string
	Type            string
	Config          map[string]string
	ConfigEnc       []byte // AES-256-GCM 密文（JSON），落库原样
	Enabled         bool
	TimeoutMS       int // 0 = 用全局
	Status          string
	State           string
	LastOKAt        int64
	LastError       string
	LastErrorAt     int64
	ProbeLastAt     int64
	ProbeLastStatus string
	CreatedAt       int64
	UpdatedAt       int64
}

type Group struct {
	ID          string
	Name        string
	Description string
	MemberIDs   []string
	CreatedAt   int64
	UpdatedAt   int64
}

type TargetRef struct {
	Kind  string // group / channel
	RefID string
}

// Message 对应 messages 表（10.1）。
type Message struct {
	ID              string
	Target          string
	TargetType      string
	WaitLevel       string
	WaitAppliedMS   int
	Title           string
	Content         string
	ContentLen      int
	Link            string
	ContentType     string
	Kind            string
	RetryOf         string
	Source          string
	DedupHash       string
	Status          string
	ChannelTotal    int
	ChannelSuccess  int
	ChannelFailed   int
	ChannelSkipped  int
	FallbackUsed    bool
	FallbackChannel string
	SourceIP        string
	UserAgent       string
	DurationMS      int64
	RecoverCount    int
	CreatedAt       int64
	FinishedAt      int64
}

// Delivery 对应 deliveries 表，一次尝试一条（FR-05 BR-05-05）。
type Delivery struct {
	ID            string
	MessageID     string
	ChannelID     string
	ChannelName   string
	ChannelType   string
	Phase         string
	Attempt       int
	Status        string
	SkipReason    string
	HTTPStatus    int
	PlatformMsgID string
	ErrorCode     string
	ErrorMsg      string
	LatencyMS     int64
	Truncated     bool
	CreatedAt     int64
}

// Settings 是 settings 表的类型化视图（FR-15）。
type Settings struct {
	CallTokenHash     string
	FallbackChannelID string

	RetryMax         int
	RetryBackoff     []time.Duration
	ChannelTimeout   time.Duration
	ChannelBudget    time.Duration
	WaitLow          time.Duration
	WaitNormal       time.Duration
	WaitHigh         time.Duration
	WaitDefaultLevel string
	GlobalQPS        int
	LogLevel         string
	RetentionDays    int
	TrustProxy       bool
	LogContent       bool
	DedupEnabled     bool
	DedupWindow      time.Duration
	DedupMax         int
	ConfigVersion    int64
	SetupDone        bool

	ProbeEnabled    bool
	ProbePeriod     string // daily / weekly / monthly
	ProbeTime       string // HH:mm
	ProbeWeekday    int
	ProbeMonthday   int
	ProbeContent    string
	ProbeLastAt     int64
	ProbeLastStatus string
}

func (s Settings) WaitFor(level string) time.Duration {
	switch level {
	case "low":
		return s.WaitLow
	case "high":
		return s.WaitHigh
	default:
		return s.WaitNormal
	}
}

// Defaults 与 FR-15 默认值一致。
func Defaults() map[string]string {
	return map[string]string{
		"fallback_channel_id": "",
		"retry_max":           "2",
		"retry_backoff":       "1s,3s",
		"channel_timeout_ms":  "5000",
		"channel_budget_ms":   "15000",
		"wait_low_ms":         "0",
		"wait_normal_ms":      "2000",
		"wait_high_ms":        "10000",
		"wait_default_level":  "normal",
		"global_qps":          "10",
		"log_level":           "info",
		"retention_days":      "30",
		"trust_proxy":         "false",
		"log_content":         "true",
		"dedup_enabled":       "true",
		"dedup_window_s":      "60",
		"dedup_max":           "3",
		"config_version":      "1",
		"setup_done":          "false",
		"probe_enabled":       "false",
		"probe_period":        "weekly",
		"probe_time":          "09:00",
		"probe_weekday":       "1",
		"probe_monthday":      "1",
		"probe_content":       "[自检] 忽略此消息",
		"probe_last_at":       "0",
		"probe_last_status":   "",
	}
}
