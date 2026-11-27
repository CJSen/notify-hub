package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// defaultAPIBase 是 Telegram Bot API 端点；可用 NH_TELEGRAM_API_BASE 指向自建网关或联调桩。
	defaultAPIBase = "https://api.telegram.org"
	maxRespBody    = 64 << 10
	apiTimeout     = 15 * time.Second
)

func apiBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("NH_TELEGRAM_API_BASE")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultAPIBase
}

// client 是 Bot API 的最小封装；HTTP 客户端复用主程序的连接池。
type client struct {
	hc    *http.Client
	base  string
	token string
}

func newClient(env *contract.Env, token string) *client {
	hc := (*http.Client)(nil)
	if env != nil {
		hc = env.HTTP
	}
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	return &client{hc: hc, base: apiBaseURL(), token: strings.TrimSpace(token)}
}

// envelope 是 Bot API 的统一响应包：{ok, result, description, error_code, parameters}。
type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// call 以 JSON POST 调用某个方法。返回的错误一定是 *adapter.Error（网络/超时也归一）。
func (c *client) call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if c.token == "" {
		return nil, adapter.NewError(adapter.ErrConfig, 0, "", "缺少 bot_token")
	}
	var body []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, adapter.NewError(adapter.ErrConfig, 0, "", "请求体序列化失败: "+err.Error())
		}
		body = b
	}
	url := c.base + "/bot" + c.token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Telegram Bot API: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, adapter.NewError(classifyHTTP(resp.StatusCode, ""), resp.StatusCode, "", "Bot API 返回内容无法解析")
	}
	if !env.OK {
		ae := mapAPIError(resp.StatusCode, env.ErrorCode, env.Description)
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			ae.RetryAfter = time.Duration(env.Parameters.RetryAfter) * time.Second
		}
		return nil, ae
	}
	return env.Result, nil
}

// classifyHTTP 把 HTTP 状态码折成 adapter 的错误分类。
func classifyHTTP(status int, desc string) error {
	switch {
	case status == http.StatusTooManyRequests:
		return adapter.ErrRetryable
	case status == http.StatusUnauthorized, status == http.StatusNotFound:
		return adapter.ErrConfig
	case status == http.StatusForbidden:
		if isChatProblem(desc) {
			return adapter.ErrInvalid
		}
		return adapter.ErrConfig
	case status >= 500:
		return adapter.ErrRetryable
	case status >= 400:
		if strings.Contains(strings.ToLower(desc), "too long") {
			return adapter.ErrContent
		}
		return adapter.ErrInvalid
	default:
		return adapter.ErrRetryable
	}
}

func mapAPIError(status, code int, desc string) *adapter.Error {
	if status == 0 {
		status = code
	}
	kind := classifyHTTP(status, desc)
	return adapter.NewError(kind, status, strconv.Itoa(code), strings.TrimSpace(desc))
}

// isChatProblem 判定「目标不可用」，这类错误重试没有意义。
func isChatProblem(desc string) bool {
	d := strings.ToLower(desc)
	for _, kw := range []string{
		"chat not found", "peer_id_invalid", "user not found", "bot was blocked",
		"bot is not a member", "bot was kicked", "not enough rights",
		"group chat was upgraded", "chat_write_forbidden", "have no rights",
	} {
		if strings.Contains(d, kw) {
			return true
		}
	}
	return false
}

// --- 平台方法 ---

type botInfo struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

func (c *client) getMe(ctx context.Context) (*botInfo, error) {
	raw, err := c.call(ctx, "getMe", nil)
	if err != nil {
		return nil, err
	}
	var out botInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "getMe 返回内容无法解析")
	}
	return &out, nil
}

type chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

func (c chat) display() string {
	switch {
	case c.Title != "":
		return c.Title
	case c.Username != "":
		return "@" + c.Username
	case c.FirstName != "" || c.LastName != "":
		return strings.TrimSpace(c.FirstName + " " + c.LastName)
	default:
		return strconv.FormatInt(c.ID, 10)
	}
}

type update struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Chat chat `json:"chat"`
	} `json:"message"`
	ChannelPost *struct {
		Chat chat `json:"chat"`
	} `json:"channel_post"`
	MyChatMember *struct {
		Chat chat `json:"chat"`
	} `json:"my_chat_member"`
}

// getUpdates 拉取最近的更新，用于「让用户先给机器人发一句话」后自动取 chat_id。
// 注意：机器人设置了 webhook 时 Telegram 会拒绝 getUpdates。
func (c *client) getUpdates(ctx context.Context) ([]chat, error) {
	raw, err := c.call(ctx, "getUpdates", map[string]any{
		"limit":           100,
		"timeout":         0,
		"allowed_updates": []string{"message", "channel_post", "my_chat_member"},
	})
	if err != nil {
		return nil, err
	}
	var ups []update
	if err := json.Unmarshal(raw, &ups); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "getUpdates 返回内容无法解析")
	}
	seen := map[int64]bool{}
	out := make([]chat, 0, len(ups))
	for _, u := range ups {
		var c *chat
		switch {
		case u.Message != nil:
			c = &u.Message.Chat
		case u.ChannelPost != nil:
			c = &u.ChannelPost.Chat
		case u.MyChatMember != nil:
			c = &u.MyChatMember.Chat
		}
		if c == nil || c.ID == 0 || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		out = append(out, *c)
	}
	return out, nil
}

type sendPayload struct {
	ChatID         string `json:"chat_id"`
	Text           string `json:"text"`
	ThreadID       int    `json:"message_thread_id,omitempty"`
	DisablePreview bool   `json:"disable_web_page_preview,omitempty"`
}

type sentMessage struct {
	MessageID int64 `json:"message_id"`
}

func (c *client) sendMessage(ctx context.Context, p sendPayload) (string, error) {
	raw, err := c.call(ctx, "sendMessage", p)
	if err != nil {
		return "", err
	}
	var out sentMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", nil // 已送达但解析不出 id：不算失败
	}
	if out.MessageID == 0 {
		return "", nil
	}
	return strconv.FormatInt(out.MessageID, 10), nil
}
