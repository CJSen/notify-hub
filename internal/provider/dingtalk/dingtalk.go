package dingtalk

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
	"sync"
	"time"
)

// dingtalk.go 是钉钉开放平台的最小 HTTP 客户端：
// 只做三件事——换 accessToken、发群消息、发单聊消息。
// 不引入官方 SDK：这套接口用不到事件、卡片、通讯录，SDK 会把整棵依赖树拖进来。
//
// 参考实现：astrBot 的 dingtalk 适配器（同样的三个接口，同样的 token 头）。
const (
	defaultBase = "https://api.dingtalk.com"
	// tokenSkew 提前量：accessToken 有效期 7200 秒，提前 5 分钟换新的，
	// 避免临界点上刚好过期导致一次投递失败。
	tokenSkew = 5 * time.Minute
	// maxBody 限制上游响应读取量，防止异常响应撑爆内存。
	maxBody = 1 << 20
)

// apiError 承载钉钉返回的业务错误。
//
// 钉钉的错误码是字符串（invalidParameter.msgKey.invalid 这类），
// 且限流、限流超量也可能以 HTTP 400 返回，因此不能只按状态码分类——
// 分类逻辑见 sender.go 的 classify。
type apiError struct {
	Code       string
	Msg        string
	HTTPStatus int
}

func (e *apiError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("钉钉接口报错 code=%s：%s", e.Code, e.Msg)
	}
	return fmt.Sprintf("钉钉接口报错：%s（http=%d）", e.Msg, e.HTTPStatus)
}

// apiClient 持有共享 HTTP 客户端与 accessToken 缓存。
// token 按 AppKey 缓存：同应用多通道共用一份，不会每次投递都换 token。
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
	// NH_DINGTALK_BASE 便于联调与私有化部署；生产默认开放平台。
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("NH_DINGTALK_BASE")), "/")
	if base == "" {
		base = defaultBase
	}
	return &apiClient{base: base, hc: hc, tokens: map[string]cachedToken{}, now: time.Now}
}

// AccessToken 取（或复用）企业内部应用的 accessToken。
func (c *apiClient) AccessToken(ctx context.Context, appKey, secret string) (string, error) {
	c.mu.Lock()
	if t, ok := c.tokens[appKey]; ok && c.now().Before(t.exp) {
		c.mu.Unlock()
		return t.token, nil
	}
	c.mu.Unlock()

	var resp struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int    `json:"expireIn"`
	}
	body := map[string]string{"appKey": appKey, "appSecret": secret}
	if err := c.do(ctx, http.MethodPost, "/v1.0/oauth2/accessToken", "", body, &resp); err != nil {
		return "", err
	}
	if resp.AccessToken == "" {
		return "", &apiError{Msg: "凭证校验未通过，未返回 accessToken"}
	}

	ttl := time.Duration(resp.ExpireIn) * time.Second
	if ttl <= 0 {
		ttl = 2 * time.Hour // 上游没给有效期时按官方默认值兜底
	}
	skew := tokenSkew
	if ttl <= 2*skew {
		skew = ttl / 2
	}
	c.mu.Lock()
	c.tokens[appKey] = cachedToken{token: resp.AccessToken, exp: c.now().Add(ttl - skew)}
	c.mu.Unlock()
	return resp.AccessToken, nil
}

// invalidate 丢弃某个应用的 token 缓存（token 被提前作废时调用）。
func (c *apiClient) invalidate(appKey string) {
	c.mu.Lock()
	delete(c.tokens, appKey)
	c.mu.Unlock()
}

// SendGroup 向群投递一条消息，返回 processQueryKey（加密消息 id，可用于查已读/撤回）。
//
// msgParam 必须是「JSON 序列化后的字符串」而不是对象——这是这个接口最容易
// 写错的地方：外层 body 里 msgParam 是 string，真正的字段在里层 JSON 中。
func (c *apiClient) SendGroup(ctx context.Context, token, robotCode, openConversationID, msgKey, msgParam string) (string, error) {
	body := map[string]any{
		"robotCode":          robotCode,
		"openConversationId": openConversationID,
		"msgKey":             msgKey,
		"msgParam":           msgParam,
	}
	var resp struct {
		ProcessQueryKey string `json:"processQueryKey"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1.0/robot/groupMessages/send", token, body, &resp); err != nil {
		return "", err
	}
	return resp.ProcessQueryKey, nil
}

// otResult 是单聊批量发送的返回。
//
// 批量接口即使 HTTP 200，也可能把某些 userId 判定为不存在或被限流：
// 只发一个人时这两种情况都等价于「这条没发出去」，必须在调用方显式处理，
// 否则投递日志会记成 ok，而人根本没收到。
type otResult struct {
	ProcessQueryKey           string   `json:"processQueryKey"`
	InvalidStaffIDList        []string `json:"invalidStaffIdList"`
	FlowControlledStaffIDList []string `json:"flowControlledStaffIdList"`
}

// SendUser 向单个成员投递消息。
func (c *apiClient) SendUser(ctx context.Context, token, robotCode, userID, msgKey, msgParam string) (otResult, error) {
	body := map[string]any{
		"robotCode": robotCode,
		"userIds":   []string{userID},
		"msgKey":    msgKey,
		"msgParam":  msgParam,
	}
	var resp otResult
	if err := c.do(ctx, http.MethodPost, "/v1.0/robot/oToMessages/batchSend", token, body, &resp); err != nil {
		return otResult{}, err
	}
	return resp, nil
}

// do 发一次请求并统一处理钉钉的响应壳（code / message）。
//
// 传输层失败原样返回连网错误，交给调用方按 ErrRetryable 归类；
// 业务失败返回 *apiError，由 classify 决定是否可重试。
func (c *apiClient) do(ctx context.Context, method, path, token string, body, out any) error {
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
		req.Header.Set("x-acs-dingtalk-access-token", token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))

	var head struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &head)

	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(head.Message)
		if msg == "" {
			msg = snippet(raw)
		}
		return &apiError{Code: head.Code, Msg: msg, HTTPStatus: resp.StatusCode}
	}
	// 少数场景 HTTP 200 仍带业务错误码，统一按失败处理。
	if head.Code != "" {
		return &apiError{Code: head.Code, Msg: head.Message, HTTPStatus: resp.StatusCode}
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

// asAPIError 取业务错误；不是业务错误时返回 nil（连网/超时属于后者）。
func asAPIError(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}
