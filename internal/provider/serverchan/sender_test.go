package serverchan

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const sc3TestKey = "sctp12345tABCDEFGHIJKLMNOP"

// 真实线上复现：Server酱³ 成功时返回 code=0、data.errno=0，但 data.error 为 "SUCCESS"，
// 不能因此判失败（否则会触发 fallback 重复推送）。
func TestHandleResponseSC3SuccessWithTextError(t *testing.T) {
	raw := `{"code":0,"message":"","data":{"pushid":"P123","readkey":"RK","errno":0,"error":"SUCCESS"}}`
	id, err := handleResponse(http.StatusOK, []byte(raw))
	if err != nil {
		t.Fatalf("成功响应被误判为失败: %v", err)
	}
	if id != "P123" {
		t.Fatalf("pushid = %q，期望 P123", id)
	}
}

func TestHandleResponseSC3SuccessPlain(t *testing.T) {
	raw := `{"code":0,"message":"","data":{"pushid":"P456","readkey":"RK","errno":0,"error":""}}`
	id, err := handleResponse(http.StatusOK, []byte(raw))
	if err != nil || id != "P456" {
		t.Fatalf("id=%q err=%v，期望 P456 / nil", id, err)
	}
}

func TestHandleResponseErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		kind   error
	}{
		{"sc3 bad key", 200, `{"code":40001,"message":"bad sendkey","data":{}}`, adapter.ErrConfig},
		{"sc3 quota", 200, `{"code":40001,"message":"超过当天发送次数","data":{}}`, adapter.ErrConfig},
		{"sc3 data errno", 200, `{"code":0,"message":"","data":{"errno":40002,"error":"超过限制"}}`, adapter.ErrInvalid},
		{"turbo bad key", 200, `{"errno":40001,"errmsg":"bad sendkey"}`, adapter.ErrConfig},
		{"turbo rate", 200, `{"errno":40009,"errmsg":"too many requests"}`, adapter.ErrRetryable},
		{"http 500", 500, `oops`, adapter.ErrRetryable},
		{"http 404", 404, `not found`, adapter.ErrConfig},
		{"html 200", 200, `<html>gateway</html>`, adapter.ErrInvalid},
		{"missing code", 200, `{"message":"x"}`, adapter.ErrInvalid},
	}
	for _, c := range cases {
		_, err := handleResponse(c.status, []byte(c.body))
		if err == nil {
			t.Errorf("%s: 期望报错，得到 nil", c.name)
			continue
		}
		if !errors.Is(err, c.kind) {
			t.Errorf("%s: kind = %v，期望 %v（err=%v）", c.name, err, c.kind, err)
		}
	}
	// Turbo 成功
	if _, err := handleResponse(200, []byte(`{"errno":0,"errmsg":"success","data":{"pushid":"x"}}`)); err != nil {
		t.Fatalf("Turbo 成功响应被误判: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendSuccessSC3(t *testing.T) {
	var form url.Values
	var reqURL string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		reqURL = r.URL.String()
		b, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(b))
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"message":"","data":{"pushid":"P789","readkey":"RK","errno":0,"error":"SUCCESS"}}`)),
			Request:    r,
		}, nil
	})}

	s := newSender(&contract.Env{HTTP: hc}, "serverchan")
	res, err := s.Send(context.Background(), map[string]string{"send_key": sc3TestKey},
		adapter.Message{Title: "标题", Content: "正文"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if !strings.Contains(reqURL, "12345.push.ft07.com/send/"+sc3TestKey+".send") {
		t.Fatalf("请求地址不对: %s", reqURL)
	}
	if res.PlatformMsgID != "P789" {
		t.Fatalf("PlatformMsgID = %q，期望 P789", res.PlatformMsgID)
	}
	if form.Get("title") != "标题" || form.Get("desp") != "正文" {
		t.Fatalf("表单字段不对: %v", form)
	}
}
