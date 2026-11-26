package qq

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"notifyhub/internal/adapter"
)

func newFake(t *testing.T) (*httptest.Server, *int32, *[]string) {
	t.Helper()
	var tokenCalls int32
	var bodies []string
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenCalls, 1)
		if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
			t.Errorf("token 请求缺少 Content-Type")
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-1", "expires_in": 7200})
	})
	mux.HandleFunc("/v2/groups/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "QQBot ") {
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]any{"code": 401, "message": "unauthorized"})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		json.NewEncoder(w).Encode(map[string]any{"id": "msg-1", "timestamp": "1700000000"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &tokenCalls, &bodies
}

func cfg() map[string]string {
	return map[string]string{
		"app_id": "1000", "app_secret": "s3cret", "target_type": "group", "target_id": "G1",
	}
}

func TestSendAndTokenCache(t *testing.T) {
	srv, tokenCalls, bodies := newFake(t)
	s := New(srv.Client(), WithTokenURL(srv.URL+"/app/getAppAccessToken"), WithAPIBase(srv.URL))

	for i := 0; i < 3; i++ {
		res, err := s.Send(context.Background(), cfg(), adapter.Message{Title: "标题", Content: "正文", Link: "https://a.b/c"})
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		if res.PlatformMsgID != "msg-1" {
			t.Fatalf("msg id = %q", res.PlatformMsgID)
		}
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Fatalf("access_token 应共享缓存，实际请求 %d 次", got)
	}
	if len(*bodies) != 3 {
		t.Fatalf("bodies = %d", len(*bodies))
	}
	var payload struct {
		Content string `json:"content"`
		MsgType int    `json:"msg_type"`
	}
	if err := json.Unmarshal([]byte((*bodies)[0]), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.MsgType != 0 {
		t.Fatalf("msg_type = %d", payload.MsgType)
	}
	want := "【标题】\n正文\n\nhttps://a.b/c"
	if payload.Content != want {
		t.Fatalf("content = %q", payload.Content)
	}
}

func TestTruncate(t *testing.T) {
	srv, _, bodies := newFake(t)
	s := New(srv.Client(), WithTokenURL(srv.URL+"/app/getAppAccessToken"), WithAPIBase(srv.URL))

	long := strings.Repeat("汉", 1200)
	res, err := s.Send(context.Background(), cfg(), adapter.Message{Content: long})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("应标记截断")
	}
	var payload struct {
		Content string `json:"content"`
	}
	json.Unmarshal([]byte((*bodies)[0]), &payload)
	if n := len([]rune(payload.Content)); n > 1000 {
		t.Fatalf("截断后 %d 字符，超过上限", n)
	}
	if !strings.HasSuffix(payload.Content, "…（内容已截断）") {
		t.Fatalf("缺少截断提示: ...%s", payload.Content[len(payload.Content)-20:])
	}
}

func TestErrorMapping(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]any{"code": 100007, "message": "appid invalid"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(srv.Client(), WithTokenURL(srv.URL+"/app/getAppAccessToken"), WithAPIBase(srv.URL))

	_, err := s.Send(context.Background(), cfg(), adapter.Message{Content: "x"})
	if !errors.Is(err, adapter.ErrConfig) {
		t.Fatalf("want ErrConfig, got %v", err)
	}
	if adapter.ErrorCode(err) != "config_error" {
		t.Fatalf("code = %s", adapter.ErrorCode(err))
	}
}

func TestRateLimitRetryAfter(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/v2/groups/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(429)
		json.NewEncoder(w).Encode(map[string]any{"code": 22009, "message": "too many requests"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(srv.Client(), WithTokenURL(srv.URL+"/app/getAppAccessToken"), WithAPIBase(srv.URL))

	_, err := s.Send(context.Background(), cfg(), adapter.Message{Content: "x"})
	if !errors.Is(err, adapter.ErrRetryable) {
		t.Fatalf("want retryable, got %v", err)
	}
	if adapter.RetryAfterOf(err).Seconds() != 3 {
		t.Fatalf("retry_after = %v", adapter.RetryAfterOf(err))
	}
	if adapter.ErrorCode(err) != "rate_limited" {
		t.Fatalf("code = %s", adapter.ErrorCode(err))
	}
}

func TestValidate(t *testing.T) {
	s := New(nil)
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
