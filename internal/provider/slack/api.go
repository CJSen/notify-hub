package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// defaultAPIBase 是 Slack Web API 端点；可用 NH_SLACK_API_BASE 指向自建网关或联调桩。
	defaultAPIBase = "https://slack.com/api"
	maxRespBody    = 512 << 10
	apiTimeout     = 15 * time.Second
	// listPageSize / maxListPages 控制一次列举的规模：200/页 × 3 页足够覆盖
	// 绝大多数工作区，再多就该手填频道 ID 了。
	listPageSize = 200
	maxListPages = 3
)

func apiBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("NH_SLACK_API_BASE")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultAPIBase
}

// apiClient 是 Slack Web API 的最小封装；HTTP 客户端复用主程序的连接池。
type apiClient struct {
	hc    *http.Client
	base  string
	token string
}

func newAPI(env *contract.Env, token string) *apiClient {
	var hc *http.Client
	if env != nil {
		hc = env.HTTP
	}
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	return &apiClient{hc: hc, base: apiBaseURL(), token: strings.TrimSpace(token)}
}

// apiError 保留 Slack 的业务错误码（ok=false 时的 error 字段）与 HTTP 状态。
// Slack 的失败绝大多数是 HTTP 200 + {"ok":false,"error":"…"}，
// 只看状态码会把「凭据错」当成成功，所以必须解包。
//
// Needed 只有 missing_scope 才有值：Slack 会在响应里直接告诉你要补哪些 scope，
// 比让用户去翻文档猜「到底缺哪个」有用得多。
type apiError struct {
	Method     string
	Code       string
	Status     int
	Needed     string
	Provided   string
	RetryAfter time.Duration
}

func (e *apiError) Error() string {
	var s string
	if e.Status != 0 && e.Status != http.StatusOK {
		s = fmt.Sprintf("Slack %s 返回 %s（HTTP %d）", e.Method, e.Code, e.Status)
	} else {
		s = fmt.Sprintf("Slack %s 返回 %s", e.Method, e.Code)
	}
	if e.Needed != "" {
		s += "，缺少权限：" + e.Needed
	}
	return s
}

func asAPIError(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

// call 调用一个 Web API 方法，返回原始 JSON。失败一定是 *apiError 或 adapter.Error。
func (c *apiClient) call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if c.token == "" {
		return nil, adapter.NewError(adapter.ErrConfig, 0, "", "缺少 bot_token")
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, adapter.NewError(adapter.ErrConfig, 0, "", "请求体序列化失败: "+err.Error())
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+method, body)
	if err != nil {
		return nil, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Slack API: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	// 429 是少数不以 ok=false 表达的错误，先按状态码处理。
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &apiError{
			Method:     method,
			Code:       "ratelimited",
			Status:     resp.StatusCode,
			RetryAfter: retryAfterOf(resp),
		}
	}
	if resp.StatusCode >= 500 {
		return nil, &apiError{Method: method, Code: "server_error", Status: resp.StatusCode}
	}

	var env struct {
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
		Needed   string `json:"needed"`
		Provided string `json:"provided"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, resp.StatusCode, "", "Slack 返回内容无法解析（"+method+"）")
	}
	if !env.OK {
		code := strings.TrimSpace(env.Error)
		if code == "" {
			code = "unknown_error"
		}
		return nil, &apiError{
			Method:   method,
			Code:     code,
			Status:   resp.StatusCode,
			Needed:   strings.TrimSpace(env.Needed),
			Provided: strings.TrimSpace(env.Provided),
		}
	}
	return raw, nil
}

// retryAfterOf 读 Retry-After（秒）。Slack 只给整秒。
func retryAfterOf(resp *http.Response) time.Duration {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	var secs int
	if _, err := fmt.Sscanf(v, "%d", &secs); err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// --- 平台方法 ---

type authInfo struct {
	URL               string `json:"url"`
	Team              string `json:"team"`
	User              string `json:"user"`
	TeamID            string `json:"team_id"`
	UserID            string `json:"user_id"`
	BotID             string `json:"bot_id"`
	EnterpriseInstall bool   `json:"is_enterprise_install"`
}

func (c *apiClient) authTest(ctx context.Context) (*authInfo, error) {
	raw, err := c.call(ctx, "auth.test", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out authInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "auth.test 返回内容无法解析")
	}
	return &out, nil
}

type conversation struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	User       string `json:"user"` // im 类型才有：对方用户 ID
	IsChannel  bool   `json:"is_channel"`
	IsPrivate  bool   `json:"is_private"`
	IsIM       bool   `json:"is_im"`
	IsMpim     bool   `json:"is_mpim"`
	IsMember   bool   `json:"is_member"`
	IsArchived bool   `json:"is_archived"`
	NumMembers int    `json:"num_members"`
}

// isUserID 粗判 Slack 用户 ID：U / W 开头、6–15 位大写字母数字。
// 频道 ID 是 C（公开）/ G（私密）/ D（私聊），频道名一律小写，首字母与大小写都不冲突。
// 老工作区的 ID 可能只有 7–8 位，下限放宽到 6；认错了也不致命——
// conversations.open 会回 user_not_found 而不是把消息发到错地方。
func isUserID(v string) bool {
	if len(v) < 6 || len(v) > 15 {
		return false
	}
	if v[0] != 'U' && v[0] != 'W' {
		return false
	}
	for _, r := range v[1:] {
		if !(r >= '0' && r <= '9') && !(r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// openIM 打开（或复用）与指定用户的私聊，返回 DM 频道 ID。
// conversations.open 幂等：已有私聊直接返回原频道，不会重复建会话。
// 这是「对方从没跟机器人说过话也能发私聊」的唯一入口，需要 im:write。
func (c *apiClient) openIM(ctx context.Context, userID string) (string, error) {
	raw, err := c.call(ctx, "conversations.open", map[string]any{"users": userID})
	if err != nil {
		return "", err
	}
	var out struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", adapter.NewError(adapter.ErrRetryable, 0, "", "conversations.open 返回内容无法解析")
	}
	if id := strings.TrimSpace(out.Channel.ID); id != "" {
		return id, nil
	}
	return "", adapter.NewError(adapter.ErrInvalid, 0, "no_channel", "无法建立与用户 "+userID+" 的私聊（conversations.open 未返回频道 ID）")
}

// member 是 users.list 里我们关心的字段。
type member struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
	IsBot   bool   `json:"is_bot"`
	Profile struct {
		DisplayName string `json:"display_name"`
		RealName    string `json:"real_name"`
	} `json:"profile"`
}

// displayName 挑一个能认人的名字：显示名优先，其次真名，最后退回账号名。
func (m member) displayName() string {
	for _, s := range []string{m.Profile.DisplayName, m.Profile.RealName, m.Name} {
		if v := strings.TrimSpace(s); v != "" {
			return v
		}
	}
	return m.ID
}

// users 列举工作区成员，让用户能直接选人发私聊（填 U… 比手抄 ID 靠谱）。
//
// 需要 users:read。缺权限时只返回提示、不返回错误：列成员是锦上添花，
// 手填用户 ID 照样能发，不该因为这个把整个选择器挡在门外。
func (c *apiClient) users(ctx context.Context) (out []member, note string) {
	var cursor string
	more := false
	for page := 0; page < maxListPages; page++ {
		payload := map[string]any{"limit": listPageSize}
		if cursor != "" {
			payload["cursor"] = cursor
		}
		raw, err := c.call(ctx, "users.list", payload)
		if err != nil {
			if ae := asAPIError(err); ae != nil && strings.Contains(ae.Code, "missing_scope") {
				return nil, "缺少 users:read 权限，没能列出成员；可直接手填用户 ID（U…）"
			}
			return nil, "成员列表未能读取：" + err.Error()
		}
		var resp struct {
			Members          []member `json:"members"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, "成员列表返回内容无法解析"
		}
		for _, m := range resp.Members {
			// 已注销、机器人、Slackbot 都不能当私聊对象。
			if m.Deleted || m.IsBot || m.ID == "" || m.ID == "USLACKBOT" {
				continue
			}
			out = append(out, m)
		}
		cursor = strings.TrimSpace(resp.ResponseMetadata.NextCursor)
		if cursor == "" {
			break
		}
		more = true
	}
	if more {
		// 大工作区一次拉不完；搜索只覆盖已拉到的这部分，得说清楚。
		note = fmt.Sprintf("成员较多，只列出了前 %d 个；没搜到就直接手填用户 ID", len(out))
	}
	return out, note
}

// listConversations 按类型列举并自动翻页，最多 maxListPages 页。
func (c *apiClient) listConversations(ctx context.Context, types string) ([]conversation, bool, error) {
	var (
		out      []conversation
		cursor   string
		moreLeft bool
	)
	for page := 0; page < maxListPages; page++ {
		payload := map[string]any{
			"types":            types,
			"exclude_archived": true,
			"limit":            listPageSize,
		}
		if cursor != "" {
			payload["cursor"] = cursor
		}
		raw, err := c.call(ctx, "conversations.list", payload)
		if err != nil {
			return nil, false, err
		}
		var resp struct {
			Channels         []conversation `json:"channels"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, false, adapter.NewError(adapter.ErrRetryable, 0, "", "conversations.list 返回内容无法解析")
		}
		out = append(out, resp.Channels...)
		cursor = strings.TrimSpace(resp.ResponseMetadata.NextCursor)
		if cursor == "" {
			break
		}
		moreLeft = page == maxListPages-1
	}
	return out, moreLeft, nil
}

// conversations 列举机器人可见的频道与私聊。
//
// 分三类分别拉取，任何一类权限不足都不该让整页失败：
//   - 公开 + 私密频道：先按两类一起拉；缺 groups:read 时退回只拉公开频道；
//   - 私聊（im / mpim）：best-effort，缺 im:read 时只记一条提示。
//
// 退回后仍然缺 channels:read，说明机器人只有 chat:write（只能发、不能读），
// 这时给出「去补哪几个 scope」的完整指引，比抛一句 missing_scope 有用。
func (c *apiClient) conversations(ctx context.Context) (list []conversation, truncated bool, notes []string, err error) {
	list, truncated, err = c.listConversations(ctx, "public_channel,private_channel")
	if err != nil {
		ae := asAPIError(err)
		if ae == nil || !strings.Contains(ae.Code, "missing_scope") {
			return nil, false, notes, err
		}
		notes = append(notes, "缺少 groups:read，本次只列出公开频道")
		list, truncated, err = c.listConversations(ctx, "public_channel")
		if err != nil {
			if pe := asAPIError(err); pe != nil && strings.Contains(pe.Code, "missing_scope") {
				return nil, false, notes, adapter.NewError(adapter.ErrConfig, 0, "missing_scope",
					"机器人缺少读取频道的权限（"+neededOr(pe, "channels:read")+"）：到 Slack 应用「OAuth & Permissions」→ Bot Token Scopes 补上 channels:read、groups:read、im:read、mpim:read，再到「Install App」重新安装到工作区后重试")
			}
			return nil, false, notes, err
		}
	}

	ims, moreIM, errIM := c.listConversations(ctx, "im,mpim")
	if errIM != nil {
		notes = append(notes, "私聊列表未能读取（缺少 im:read / mpim:read 权限，或工作区未开启私聊）")
	} else {
		list = append(list, ims...)
		truncated = truncated || moreIM
	}
	return list, truncated, notes, nil
}

// neededOr 返回 Slack 声明的缺失 scope；上游没带 needed 时用兜底值。
func neededOr(ae *apiError, fallback string) string {
	if s := strings.TrimSpace(ae.Needed); s != "" {
		return s
	}
	return fallback
}

// postMessage 调 chat.postMessage。返回消息 ts（Slack 的消息 ID 就是 ts）。
//
// channel 支持三种写法：频道 ID（C…）、私聊频道 ID（D…）、用户 ID（U… / W…）。
// 用户 ID 先用 conversations.open 换出 DM 频道再发，这样即使对方从没跟机器人
// 说过话也能收到——手填 D 频道 ID 做不到这点，因为那时 DM 频道还不存在。
func (c *apiClient) postMessage(ctx context.Context, channel, text string) (string, error) {
	target := strings.TrimSpace(channel)
	if isUserID(target) {
		dm, err := c.openIM(ctx, target)
		if err != nil {
			return "", err
		}
		target = dm
	}
	raw, err := c.call(ctx, "chat.postMessage", map[string]any{
		"channel": target,
		"text":    text,
		// mrkdwn 默认就是 true，显式写上避免工作区默认值变化带来的歧义；
		// 通知里的链接不展开成大预览，避免刷屏。
		"mrkdwn":       true,
		"unfurl_links": false,
		"unfurl_media": false,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", nil // 已送达但解析不出 ts：不算失败
	}
	return strings.TrimSpace(out.TS), nil
}

// postWebhook 走 Incoming Webhook。成功时 Slack 返回纯文本 "ok"，
// 失败时返回错误码文本（invalid_token / channel_not_found / invalid_payload …）。
func (c *apiClient) postWebhook(ctx context.Context, url, text string) error {
	body, err := json.Marshal(map[string]any{"text": text, "mrkdwn": true})
	if err != nil {
		return adapter.NewError(adapter.ErrConfig, 0, "", "请求体序列化失败: "+err.Error())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return adapter.NewError(adapter.ErrConfig, 0, "", "webhook_url 无法解析："+err.Error())
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Slack Webhook: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	txt := strings.TrimSpace(string(raw))

	if resp.StatusCode == http.StatusTooManyRequests {
		return &apiError{Method: "webhook", Code: "ratelimited", Status: resp.StatusCode, RetryAfter: retryAfterOf(resp)}
	}
	if resp.StatusCode >= 500 {
		return &apiError{Method: "webhook", Code: "server_error", Status: resp.StatusCode}
	}
	if resp.StatusCode >= 400 || (txt != "" && txt != "ok") {
		code := txt
		if code == "" {
			code = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		return &apiError{Method: "webhook", Code: code, Status: resp.StatusCode}
	}
	return nil
}
