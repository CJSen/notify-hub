package qq

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tencent-connect/botgo/errs"
	"github.com/tencent-connect/botgo/openapi"

	"notifyhub/internal/adapter"
)

func cfg() map[string]string {
	return map[string]string{
		"app_id": "1000", "app_secret": "s3cret", "target_type": "group", "target_id": "G1",
	}
}

func TestValidate(t *testing.T) {
	s := NewSender()
	if err := s.Validate(cfg()); err != nil {
		t.Fatal(err)
	}
	bad := cfg()
	bad["target_type"] = "channel"
	if err := s.Validate(bad); err == nil {
		t.Fatal("target_type=channel 应报错")
	}
	if err := s.Validate(map[string]string{"app_id": "1"}); err == nil {
		t.Fatal("缺参数应报错")
	}
}

func TestMeta(t *testing.T) {
	s := NewSender()
	if s.Type() != "qq_bot" {
		t.Fatalf("Type = %q", s.Type())
	}
	if s.MaxChars() != 1000 {
		t.Fatalf("MaxChars = %d", s.MaxChars())
	}
	if got := s.Rate().PerMinute; got != 16 {
		t.Fatalf("Rate = %v", got)
	}
	c := cfg()
	c["target_id"] = "  G9  "
	if k := s.RateKey(c); k != "G9" {
		t.Fatalf("RateKey = %q", k)
	}
}

func TestRender(t *testing.T) {
	text, truncated := render(adapter.Message{Title: "标题", Content: "正文", Link: "https://a.b/c"})
	if truncated {
		t.Fatal("不该标记截断")
	}
	if want := "【标题】\n正文\n\nhttps://a.b/c"; text != want {
		t.Fatalf("text = %q", text)
	}
}

func TestRenderTruncate(t *testing.T) {
	long := strings.Repeat("汉", 1200)
	text, truncated := render(adapter.Message{Content: long})
	if !truncated {
		t.Fatal("应标记截断")
	}
	if n := len([]rune(text)); n > 1000 {
		t.Fatalf("截断后 %d 字符，超过上限", n)
	}
	if !strings.HasSuffix(text, "…（内容已截断）") {
		t.Fatalf("缺少截断提示: ...%s", text[len(text)-20:])
	}
}

func TestParseAPIErrorRateLimited(t *testing.T) {
	ae := parseAPIError(http.StatusTooManyRequests,
		[]byte(`{"code":22009,"message":"too many requests","retry_after":3}`))
	if !errors.Is(ae, adapter.ErrRetryable) {
		t.Fatalf("want retryable, got %v", ae.Kind)
	}
	if ae.HTTPStatus != 429 || ae.Code != "22009" {
		t.Fatalf("status/code = %d/%q", ae.HTTPStatus, ae.Code)
	}
	if ae.RetryAfter != 3*time.Second {
		t.Fatalf("retry_after = %v", ae.RetryAfter)
	}
}

func TestParseAPIErrorClasses(t *testing.T) {
	cases := []struct {
		status int
		kind   error
	}{
		{http.StatusUnauthorized, adapter.ErrConfig},
		{http.StatusForbidden, adapter.ErrConfig},
		{http.StatusBadRequest, adapter.ErrInvalid},
		{http.StatusNotFound, adapter.ErrInvalid},
		{http.StatusInternalServerError, adapter.ErrRetryable},
		{http.StatusBadGateway, adapter.ErrRetryable},
	}
	for _, c := range cases {
		ae := parseAPIError(c.status, []byte(`{"code":1,"message":"boom"}`))
		if !errors.Is(ae, c.kind) {
			t.Fatalf("status %d: want %v, got %v", c.status, c.kind, ae.Kind)
		}
		if ae.Msg != "boom" {
			t.Fatalf("status %d: msg = %q", c.status, ae.Msg)
		}
	}
	// 非 JSON body 也要保留原文，便于落库排查
	ae := parseAPIError(http.StatusBadRequest, []byte("plain text"))
	if ae.Msg != "plain text" {
		t.Fatalf("msg = %q", ae.Msg)
	}
}

func TestWrapErrorFromBotgo(t *testing.T) {
	err := errs.New(http.StatusTooManyRequests, `{"code":22009,"message":"rate limited"}`, "trace-1")
	ae := wrapError(err, 5*time.Second, nil)
	if ae.HTTPStatus != 429 || ae.RetryAfter != 5*time.Second {
		t.Fatalf("status=%d retry_after=%v", ae.HTTPStatus, ae.RetryAfter)
	}
	if adapter.ErrorCode(ae) != "rate_limited" {
		t.Fatalf("code = %s", adapter.ErrorCode(ae))
	}

	// 凭据错误：token source 返回 "code.msg"
	ae = wrapError(errors.New("100007.appid invalid"), 0, nil)
	if !errors.Is(ae, adapter.ErrConfig) || ae.Code != "100007" {
		t.Fatalf("want config/100007, got %v/%q", ae.Kind, ae.Code)
	}
	if adapter.ErrorCode(ae) != "config_error" {
		t.Fatalf("code = %s", adapter.ErrorCode(ae))
	}

	// 网络/超时
	ae = wrapError(errors.New("dial tcp: i/o timeout"), 0, nil)
	if !errors.Is(ae, adapter.ErrRetryable) {
		t.Fatalf("want retryable, got %v", ae.Kind)
	}
	ae = wrapError(context.DeadlineExceeded, 0, context.DeadlineExceeded)
	if !errors.Is(ae, adapter.ErrRetryable) || !strings.Contains(ae.Msg, "超时") {
		t.Fatalf("want timeout retryable, got %v/%q", ae.Kind, ae.Msg)
	}
}

// TestRetryAfterFilter 校验全局响应过滤器能把 Retry-After 头写回调用方 ctx。
func TestRetryAfterFilter(t *testing.T) {
	ra := &retryAfter{}
	ctx := context.WithValue(context.Background(), retryAfterKey{}, ra)

	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set("Retry-After", "7")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.sgroup.qq.com/x", nil)
	if err := openapi.DoRespFilterChains(req, resp); err != nil {
		t.Fatal(err)
	}
	if ra.d != 7*time.Second {
		t.Fatalf("retry_after = %v", ra.d)
	}

	// 没有 ctx 值 / 没有头时不应 panic
	resp2 := &http.Response{Header: http.Header{}}
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.sgroup.qq.com/x", nil)
	if err := openapi.DoRespFilterChains(req2, resp2); err != nil {
		t.Fatal(err)
	}
}

// TestAPIEntryReuse 校验按 app_id 复用 tokenSource/OpenAPI，secret 轮换时重建。
func TestAPIEntryReuse(t *testing.T) {
	q := NewSender()
	first := q.api("1000", "s1")
	if again := q.api("1000", "s1"); again != first {
		t.Fatal("同 app_id + 同 secret 应复用同一实例")
	}
	rotated := q.api("1000", "s2")
	if rotated == first {
		t.Fatal("secret 变更后应重建实例")
	}
	if again := q.api("1000", "s2"); again != rotated {
		t.Fatal("轮换后应复用新实例")
	}
	if len(q.apis) != 1 {
		t.Fatalf("同一 app_id 只应保留 1 条 entry，实际 %d", len(q.apis))
	}
	if other := q.api("2000", "s1"); other == rotated {
		t.Fatal("不同 app_id 应各自独立")
	}
	if len(q.apis) != 2 {
		t.Fatalf("entries = %d", len(q.apis))
	}
}

// TestAPIConcurrent 校验并发取用时只创建一个实例。
func TestAPIConcurrent(t *testing.T) {
	q := NewSender()
	const n = 32
	got := make([]openapi.OpenAPI, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got[i] = q.api("1000", "s1")
		}(i)
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if got[i] != got[0] {
			t.Fatalf("并发下第 %d 个实例与首个不同", i)
		}
	}
	if len(q.apis) != 1 {
		t.Fatalf("entries = %d", len(q.apis))
	}
}
