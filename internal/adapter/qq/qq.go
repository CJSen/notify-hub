package qq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/adapter"
)

const (
	defaultTokenURL = "https://bots.qq.com/app/getAppAccessToken"
	defaultAPIBase  = "https://api.sgroup.qq.com"

	maxChars = 1000 // 官方未公开明确上限，按客户端展示效果取值（PRD 8.1）
	ratePM   = 16.0 // 平台 20 条/分/目标 × 0.8
	earlyTTL = 60 * time.Second
)

// QQ 实现 QQ 官方机器人（群 / 单聊）主动消息投递。
type QQ struct {
	client   *http.Client
	tokenURL string
	apiBase  string

	mu      sync.Mutex
	entries map[string]*tokenEntry // 按 app_id 分键，进程内共享（PRD 8.1 共享约束）
}

type tokenEntry struct {
	mu    sync.Mutex
	token string
	exp   time.Time
}

type Option func(*QQ)

func WithTokenURL(u string) Option { return func(q *QQ) { q.tokenURL = u } }
func WithAPIBase(u string) Option  { return func(q *QQ) { q.apiBase = strings.TrimRight(u, "/") } }

func New(client *http.Client, opts ...Option) *QQ {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	q := &QQ{client: client, tokenURL: defaultTokenURL, apiBase: defaultAPIBase, entries: map[string]*tokenEntry{}}
	for _, o := range opts {
		o(q)
	}
	return q
}

func (q *QQ) Type() string       { return "qq_bot" }
func (q *QQ) MaxChars() int      { return maxChars }
func (q *QQ) Rate() adapter.Rate { return adapter.Rate{PerMinute: ratePM} }

// RateKey 按 target_id 分桶：QQ 的 20 条/分是按单群/单好友计（PRD 8.1）。
func (q *QQ) RateKey(cfg map[string]string) string {
	return strings.TrimSpace(cfg["target_id"])
}

func (q *QQ) Validate(cfg map[string]string) error {
	for _, k := range []string{"app_id", "app_secret", "target_id"} {
		if strings.TrimSpace(cfg[k]) == "" {
			return fmt.Errorf("缺少必填参数 %s", k)
		}
	}
	switch strings.TrimSpace(cfg["target_type"]) {
	case "group", "c2c":
	default:
		return fmt.Errorf("target_type 必须是 group 或 c2c")
	}
	return nil
}

func (q *QQ) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error) {
	text, truncated := adapter.Truncate(adapter.BuildText(msg), maxChars, msg.Link != "")
	token, err := q.accessToken(ctx, cfg["app_id"], cfg["app_secret"])
	if err != nil {
		return adapter.Result{Truncated: truncated}, err
	}

	targetID := url.PathEscape(strings.TrimSpace(cfg["target_id"]))
	endpoint := q.apiBase + "/v2/users/" + targetID + "/messages"
	if strings.TrimSpace(cfg["target_type"]) == "group" {
		endpoint = q.apiBase + "/v2/groups/" + targetID + "/messages"
	}

	body, _ := json.Marshal(map[string]any{"content": text, "msg_type": 0})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return adapter.Result{Truncated: truncated}, adapter.NewError(adapter.ErrInvalid, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "QQBot "+token)

	resp, err := q.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return adapter.Result{Truncated: truncated}, adapter.NewError(adapter.ErrRetryable, 0, "", "请求超时: "+ctx.Err().Error())
		}
		return adapter.Result{Truncated: truncated}, adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))

	var ok struct {
		ID string `json:"id"`
	}
	if resp.StatusCode/100 == 2 {
		_ = json.Unmarshal(raw, &ok)
		return adapter.Result{PlatformMsgID: ok.ID, Truncated: truncated}, nil
	}

	var e struct {
		Code       json.RawMessage `json:"code"`
		Message    string          `json:"message"`
		ErrCode    int             `json:"err_code"`
		TraceID    string          `json:"trace_id"`
		RetryAfter json.RawMessage `json:"retry_after"`
	}
	_ = json.Unmarshal(raw, &e)
	codeStr := strings.Trim(string(e.Code), `"`)
	msgText := e.Message
	if msgText == "" {
		msgText = strings.TrimSpace(string(raw))
	}

	ae := adapter.NewError(classify(resp.StatusCode), resp.StatusCode, codeStr, msgText)
	if d := parseSeconds(e.RetryAfter); d > 0 {
		ae.RetryAfter = d
	} else if h := resp.Header.Get("Retry-After"); h != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && n > 0 {
			ae.RetryAfter = time.Duration(n) * time.Second
		}
	}
	return adapter.Result{Truncated: truncated}, ae
}

func classify(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return adapter.ErrConfig
	case status == http.StatusTooManyRequests:
		return adapter.ErrRetryable
	case status >= 500:
		return adapter.ErrRetryable
	case status >= 400:
		return adapter.ErrInvalid
	default:
		return adapter.ErrRetryable
	}
}

// accessToken 单飞刷新 + 提前 60s 过期，避免同 app_id 下多通道互相顶掉（PRD 8.1）。
func (q *QQ) accessToken(ctx context.Context, appID, secret string) (string, error) {
	appID = strings.TrimSpace(appID)
	entry := q.entry(appID)

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.token != "" && time.Now().Before(entry.exp) {
		return entry.token, nil
	}

	payload, _ := json.Marshal(map[string]string{"appId": appID, "clientSecret": secret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.tokenURL, bytes.NewReader(payload))
	if err != nil {
		return "", adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := q.client.Do(req)
	if err != nil {
		return "", adapter.NewError(adapter.ErrRetryable, 0, "", "获取 access_token 失败: "+err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode/100 != 2 {
		return "", adapter.NewError(adapter.ErrConfig, resp.StatusCode, "", "获取 access_token 失败: "+strings.TrimSpace(string(raw)))
	}

	var out struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", adapter.NewError(adapter.ErrConfig, resp.StatusCode, "", "access_token 响应无法解析")
	}
	ttl := parseSeconds(out.ExpiresIn)
	if ttl <= 0 {
		ttl = 7200 * time.Second
	}
	if ttl > earlyTTL {
		ttl -= earlyTTL
	}
	entry.token = out.AccessToken
	entry.exp = time.Now().Add(ttl)
	return entry.token, nil
}

func (q *QQ) entry(appID string) *tokenEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	e, ok := q.entries[appID]
	if !ok {
		e = &tokenEntry{}
		q.entries[appID] = e
	}
	return e
}

// invalidate 供测试使用：模拟 token 过期/被顶掉。
func (q *QQ) invalidate(appID string) {
	e := q.entry(appID)
	e.mu.Lock()
	e.token = ""
	e.exp = time.Time{}
	e.mu.Unlock()
}

func parseSeconds(raw json.RawMessage) time.Duration {
	if len(raw) == 0 {
		return 0
	}
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return 0
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	return 0
}
