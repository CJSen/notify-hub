package feishu_bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// feishu.go 是飞书开放平台的最小 HTTP 客户端：
// 只做三件事——换 tenant_access_token、发消息、列机器人所在群。
// 不引入官方 SDK：只需要三个接口，SDK 会把整套事件/卡片模型一起拖进来。

const (
	defaultBase = "https://open.feishu.cn"
	// tokenSkew 提前量：token 有效期 2 小时，提前 5 分钟换新的，
	// 避免临界点上刚好过期导致一次投递失败。
	tokenSkew = 5 * time.Minute
	// maxBody 限制上游响应读取量，防止异常响应撑爆内存。
	maxBody = 1 << 20
)

// 飞书业务错误码（HTTP 200 也可能是失败，必须解 code）。
const (
	codeTokenInvalid = 99991663 // tenant_access_token 无效或过期
	codeNoPermission = 99991672 // 应用缺少所需权限
	codeRateLimited  = 99991400 // 触发频控
	codeBotNotInChat = 230002   // 机器人不在该会话中
	codeBotDisabled  = 232025   // 应用未开启机器人能力
)

// apiError 承载飞书返回的业务错误。
type apiError struct {
	Code       int
	Msg        string
	HTTPStatus int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("飞书接口报错 code=%d：%s", e.Code, e.Msg)
}

// apiClient 持有共享 HTTP 客户端与 tenant_access_token 缓存。
// token 按 AppID 缓存：同应用多通道共用一份，不会每次投递都换 token。
type apiClient struct {
	base string
	hc   *http.Client

	mu     sync.Mutex
	tokens map[string]cachedToken

	// now 可注入，便于测试过期逻辑。
	now func() time.Time
}

type cachedToken struct {
	token string
	exp   time.Time
}

func newAPIClient(hc *http.Client) *apiClient {
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	// NH_FEISHU_BASE 便于联调与国际版（open.larksuite.com）；生产默认国内版。
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("NH_FEISHU_BASE")), "/")
	if base == "" {
		base = defaultBase
	}
	return &apiClient{base: base, hc: hc, tokens: map[string]cachedToken{}, now: time.Now}
}

// TenantToken 取（或复用）应用的 tenant_access_token。
func (c *apiClient) TenantToken(ctx context.Context, appID, secret string) (string, error) {
	c.mu.Lock()
	if t, ok := c.tokens[appID]; ok && c.now().Before(t.exp) {
		c.mu.Unlock()
		return t.token, nil
	}
	c.mu.Unlock()

	var resp struct {
		Code   int    `json:"code"`
		Msg    string `json:"msg"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	body := map[string]string{"app_id": appID, "app_secret": secret}
	if err := c.call(ctx, http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal", "", body, &resp); err != nil {
		return "", err
	}
	if resp.Token == "" {
		return "", &apiError{Code: resp.Code, Msg: "凭证校验未通过，未返回 tenant_access_token"}
	}

	ttl := time.Duration(resp.Expire) * time.Second
	skew := tokenSkew
	if ttl <= 2*skew {
		skew = ttl / 2
	}
	c.mu.Lock()
	c.tokens[appID] = cachedToken{token: resp.Token, exp: c.now().Add(ttl - skew)}
	c.mu.Unlock()
	return resp.Token, nil
}

// invalidate 丢弃某个应用的 token 缓存（token 失效时调用）。
func (c *apiClient) invalidate(appID string) {
	c.mu.Lock()
	delete(c.tokens, appID)
	c.mu.Unlock()
}

// SendText 以应用身份向 receiveID 发送文本消息，返回 message_id。
//
// content 必须是「JSON 序列化后的字符串」而不是对象——这是飞书这个接口
// 最容易写错的地方：外层 body 里 content 是 string，真正的文本在里层 JSON 中。
//
// idemKey 非空时作为请求体的 uuid 字段：飞书对相同 uuid 的请求在 1 小时内
// 至多成功发送一条，用于抵挡「超时其实已送达」引发的重复投递。留空表示不去重。
func (c *apiClient) SendText(ctx context.Context, token, receiveID, receiveIDType, text, idemKey string) (string, error) {
	inner, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"receive_id": receiveID,
		"msg_type":   "text",
		"content":    string(inner),
	}
	if idemKey != "" {
		body["uuid"] = idemKey
	}
	path := "/open-apis/im/v1/messages?receive_id_type=" + url.QueryEscape(receiveIDType)

	var resp struct {
		Data struct {
			MessageID string `json:"message_id"`
			ChatID    string `json:"chat_id"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodPost, path, token, body, &resp); err != nil {
		return "", err
	}
	return resp.Data.MessageID, nil
}

// chatItem 是「机器人所在的群」列表项。
type chatItem struct {
	ChatID      string `json:"chat_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	External    bool   `json:"external"`
}

// ListChats 拉取机器人所在的群（不含单聊）。用于扫码发现新会话。
// 最多翻 5 页（500 个群），足够覆盖实际使用，避免异常分页导致长时间阻塞。
func (c *apiClient) ListChats(ctx context.Context, token string) ([]chatItem, error) {
	const pageSize = 100
	var out []chatItem
	tokenPage := ""
	for i := 0; i < 5; i++ {
		path := "/open-apis/im/v1/chats?page_size=" + strconv.Itoa(pageSize) + "&sort_type=ByCreateTimeAsc"
		if tokenPage != "" {
			path += "&page_token=" + url.QueryEscape(tokenPage)
		}
		var resp struct {
			Data struct {
				Items     []chatItem `json:"items"`
				PageToken string     `json:"page_token"`
				HasMore   bool       `json:"has_more"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, path, token, nil, &resp); err != nil {
			return out, err
		}
		out = append(out, resp.Data.Items...)
		if !resp.Data.HasMore || resp.Data.PageToken == "" {
			break
		}
		tokenPage = resp.Data.PageToken
	}
	return out, nil
}

// botProfile 是「本应用自己的机器人」档案。
//
// 只用来自证身份：一个飞书租户里可能同时存在多个应用（测试/生产各一套），
// 管理员填错凭证时，能换到 token 却发不出消息的情况很常见。verify 时把
// 机器人名字打出来，至少能让人一眼看出「填的是哪个应用」。
type botProfile struct {
	AppName string `json:"app_name"`
	OpenID  string `json:"open_id"`
}

// BotInfo 取当前 token 对应的机器人信息（GET /open-apis/bot/v3/info）。
//
// 这个接口对自家机器人不需要额外权限；仍可能因未开通机器人能力而失败，
// 所以调用方应当容错：拿不到名字不应让整个凭证校验失败。
func (c *apiClient) BotInfo(ctx context.Context, token string) (botProfile, error) {
	var resp struct {
		Bot botProfile `json:"bot"`
	}
	if err := c.call(ctx, http.MethodGet, "/open-apis/bot/v3/info", token, nil, &resp); err != nil {
		return botProfile{}, err
	}
	return resp.Bot, nil
}

// call 发一次请求并统一处理飞书的响应壳（顶层 code / msg）。
//
// 传输层失败原样返回连网错误，交给调用方按 ErrRetryable 归类；
// 业务失败返回 *apiError，由 classify 决定是否可重试。
func (c *apiClient) call(ctx context.Context, method, path, token string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))

	var head struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return &apiError{HTTPStatus: resp.StatusCode, Msg: "响应不是合法 JSON：" + snippet(raw)}
	}
	if head.Code != 0 {
		return &apiError{Code: head.Code, Msg: head.Msg, HTTPStatus: resp.StatusCode}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return &apiError{HTTPStatus: resp.StatusCode, Msg: "响应结构无法解析：" + snippet(raw)}
		}
	}
	return nil
}

// snippet 把上游响应裁成可落库的一小段。
func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "空响应"
	}
	r := []rune(s)
	if len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// asAPIError 取业务错误；不是业务错误时返回 nil。
func asAPIError(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}
