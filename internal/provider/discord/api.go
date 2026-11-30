package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// defaultAPIBase 是 Discord REST 端点；可用 NH_DISCORD_API_BASE 指向自建网关或联调桩。
	// v10 是目前稳定版本，v6/v9 已废弃。
	defaultAPIBase = "https://discord.com/api/v10"
	maxRespBody    = 256 << 10
	apiTimeout     = 15 * time.Second
	// userAgent 是 Discord 要求的标识（缺省 Go UA 虽然能用，但出问题不好定位）。
	userAgent = "notify-hub (Discord bot, 1.0)"
)

func apiBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("NH_DISCORD_API_BASE")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultAPIBase
}

// apiClient 是 Discord REST 的最小封装；HTTP 客户端复用主程序的连接池。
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
	return &apiClient{hc: hc, base: apiBaseURL(), token: normalizeToken(token)}
}

// apiError 保留 Discord 的 HTTP 状态与业务错误码（code/message），供 classify 判重试。
type apiError struct {
	Status     int
	Code       int
	Msg        string
	RetryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("Discord 返回 HTTP %d（code=%d）：%s", e.Status, e.Code, e.Msg)
	}
	return fmt.Sprintf("Discord 返回 HTTP %d：%s", e.Status, e.Msg)
}

func asAPIError(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

// do 发起一次 REST 调用。2xx 返回原始响应体；HTTP 错误转成 *apiError，
// 网络与超时转成 adapter.ErrRetryable（两者都能被 classify 归一）。
func (c *apiClient) do(ctx context.Context, method, path string, payload any) ([]byte, error) {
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
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, adapter.NewError(adapter.ErrConfig, 0, "", err.Error())
	}
	req.Header.Set("Authorization", "Bot "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+ctx.Err().Error())
		}
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "network", "无法访问 Discord API: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	return nil, newAPIError(resp, raw)
}

func newAPIError(resp *http.Response, raw []byte) *apiError {
	e := &apiError{Status: resp.StatusCode}
	var body struct {
		Code       int     `json:"code"`
		Message    string  `json:"message"`
		RetryAfter float64 `json:"retry_after"`
	}
	_ = json.Unmarshal(raw, &body)
	e.Code = body.Code
	e.Msg = strings.TrimSpace(body.Message)
	if e.Msg == "" {
		e.Msg = snippet(raw)
	}
	if body.RetryAfter > 0 {
		e.RetryAfter = time.Duration(body.RetryAfter * float64(time.Second))
	}
	// 429 的权威退避值在响应头里；X-RateLimit-Reset-After 是秒（可带小数）。
	for _, h := range []string{"Retry-After", "X-RateLimit-Reset-After"} {
		if v := strings.TrimSpace(resp.Header.Get(h)); v != "" {
			if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
				if d := time.Duration(secs * float64(time.Second)); d > e.RetryAfter {
					e.RetryAfter = d
				}
			}
		}
	}
	return e
}

func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "上游返回错误状态"
	}
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// --- 平台方法 ---

type botUser struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
	Bot        bool   `json:"bot"`
}

func (c *apiClient) me(ctx context.Context) (*botUser, error) {
	raw, err := c.do(ctx, http.MethodGet, "/users/@me", nil)
	if err != nil {
		return nil, err
	}
	var u botUser
	if err := json.Unmarshal(raw, &u); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "users/@me 返回内容无法解析")
	}
	return &u, nil
}

type guild struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *apiClient) guilds(ctx context.Context) ([]guild, error) {
	raw, err := c.do(ctx, http.MethodGet, "/users/@me/guilds", nil)
	if err != nil {
		return nil, err
	}
	var out []guild
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "users/@me/guilds 返回内容无法解析")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Discord 频道类型。这里只关心「能直接发消息」的两种：文字频道与公告频道；
// 语音（2）、分类（4）、论坛（15，需先建帖）都不在通知场景内。
const (
	typeGuildText         = 0
	typeDM                = 1
	typeGuildAnnouncement = 5
)

type guildChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parent_id"`
}

func (c *apiClient) guildChannels(ctx context.Context, guildID string) ([]guildChannel, error) {
	raw, err := c.do(ctx, http.MethodGet, "/guilds/"+guildID+"/channels", nil)
	if err != nil {
		return nil, err
	}
	var out []guildChannel
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "guilds/channels 返回内容无法解析")
	}
	return out, nil
}

type dmChannel struct {
	ID         string `json:"id"`
	Type       int    `json:"type"`
	Recipients []struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	} `json:"recipients"`
}

// dmChannels 列出机器人已建立的私聊（DM）频道。刚建好、还没人私聊过机器人的 Bot 返回空数组。
func (c *apiClient) dmChannels(ctx context.Context) ([]dmChannel, error) {
	raw, err := c.do(ctx, http.MethodGet, "/users/@me/channels", nil)
	if err != nil {
		return nil, err
	}
	var out []dmChannel
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, adapter.NewError(adapter.ErrRetryable, 0, "", "users/@me/channels 返回内容无法解析")
	}
	return out, nil
}

// sendMessage 投递一条纯文本消息。返回平台消息 ID（解析不出时为空，不算失败）。
//
// SuppressMentions 用 allowed_mentions.parse=[] 实现：内容里的 @everyone / @here
// 不会触发任何提醒——通知渠道不该因为正文里的字样去 ping 整个服务器。
func (c *apiClient) sendMessage(ctx context.Context, channelID, content string, suppressMentions bool) (string, error) {
	body := map[string]any{"content": content}
	if suppressMentions {
		body["allowed_mentions"] = map[string]any{"parse": []string{}}
	}
	raw, err := c.do(ctx, http.MethodPost, "/channels/"+channelID+"/messages", body)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", nil // 已送达但解析不出 id：不算失败
	}
	return out.ID, nil
}
