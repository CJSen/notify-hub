package serverchan

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

func TestDetectKeyAndEndpoint(t *testing.T) {
	cases := []struct {
		key  string
		ver  keyVersion
		uid  string
		ok   bool
		url  string
	}{
		{"sctp12345tABCDEFG", keySC3, "12345", true, "https://12345.push.ft07.com/send/sctp12345tABCDEFG.send"},
		{"scx-1-abcdefghijklmnopqrstuvwx", keyMax, "1", true, "https://1.max.ft07.com/scx-1-abcdefghijklmnopqrstuvwx.send"},
		{"SCT12345Tabcdefgh", keyTurbo, "", true, "https://sctapi.ftqq.com/SCT12345Tabcdefgh.send"},
		// Max 区分大小写，大写 SCX 不识别；uid 不允许前导 0；残缺 Key 不识别。
		{"SCX-1-abcdefghijklmnopqrstuvwx", keyTurbo, "", false, ""},
		{"scx-0-abcdefghijklmnopqrstuvwx", keyTurbo, "", false, ""},
		{"scx-1-", keyTurbo, "", false, ""},
		{"scx-1-a b", keyTurbo, "", false, ""},
		{"sctp12t", keyTurbo, "", false, ""},
		{"", keyTurbo, "", false, ""},
	}
	for _, c := range cases {
		ver, uid, ok := detectKey(c.key)
		if ok != c.ok {
			t.Errorf("detectKey(%q).ok = %v，期望 %v", c.key, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if ver != c.ver || uid != c.uid {
			t.Errorf("detectKey(%q) = (%v,%q)，期望 (%v,%q)", c.key, ver, uid, c.ver, c.uid)
		}
		got, ok := endpointFor(c.key)
		if !ok || got != c.url {
			t.Errorf("endpointFor(%q) = %q，期望 %q", c.key, got, c.url)
		}
	}
}

func TestValidateKeyForms(t *testing.T) {
	okKeys := []string{"sctp12345tABC", "scx-1-token", "SCT12345678"}
	for _, k := range okKeys {
		if err := Validate(Config{SendKey: k}); err != nil {
			t.Errorf("Validate(%q) = %v，期望通过", k, err)
		}
	}
	if err := Validate(Config{SendKey: "bad"}); err == nil {
		t.Fatal("非法 send_key 应报错")
	}
}

// sendWith 用可替换的 RoundTripper 抓取表单并返回固定响应。
func sendWith(t *testing.T, key string, cfg map[string]string, msg adapter.Message) (url.Values, string, adapter.Result, error) {
	t.Helper()
	var form url.Values
	var reqURL string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		reqURL = r.URL.String()
		b, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(b))
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"message":"","data":{"pushid":"P1","errno":0,"error":"SUCCESS"}}`)),
			Request:    r,
		}, nil
	})}
	s := newSender(&contract.Env{HTTP: hc}, "serverchan")
	cfg["send_key"] = key
	res, err := s.Send(context.Background(), cfg, msg)
	return form, reqURL, res, err
}

func TestSendMaxKeyUsesMaxEndpointAndTags(t *testing.T) {
	key := "scx-1-AbCdEf0123456789"
	form, reqURL, res, err := sendWith(t, key, map[string]string{
		"tags": "告警|日报", "channel": "9", "openid": "oXXX",
	}, adapter.Message{Title: "标题", Content: "正文", Link: "https://example.com"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if reqURL != "https://1.max.ft07.com/"+key+".send" {
		t.Fatalf("Max 请求地址不对: %s", reqURL)
	}
	if form.Get("tags") != "告警|日报" {
		t.Fatalf("Max 应带 tags，得到 %v", form)
	}
	// Max 不支持 channel/openid/noip
	for _, k := range []string{"channel", "openid", "noip"} {
		if form.Has(k) {
			t.Fatalf("Max 不应带 %s，得到 %v", k, form)
		}
	}
	if res.PlatformMsgID != "P1" {
		t.Fatalf("PlatformMsgID = %q，期望 P1", res.PlatformMsgID)
	}
}

func TestSendTurboExtraParams(t *testing.T) {
	form, reqURL, _, err := sendWith(t, "SCT12345678ABCDEF", map[string]string{
		"channel": "9", "openid": "oA,oB", "noip": "true", "tags": "忽略",
	}, adapter.Message{Title: "标题", Content: "正文"})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if reqURL != "https://sctapi.ftqq.com/SCT12345678ABCDEF.send" {
		t.Fatalf("Turbo 请求地址不对: %s", reqURL)
	}
	if form.Get("channel") != "9" || form.Get("openid") != "oA,oB" || form.Get("noip") != "1" {
		t.Fatalf("Turbo 扩展参数不对: %v", form)
	}
	if form.Has("tags") {
		t.Fatalf("Turbo 不应带 tags: %v", form)
	}
}

func TestParseConfigNoIPNormalize(t *testing.T) {
	for _, v := range []string{"1", "true", "on", "YES", " 1 "} {
		if got := ParseConfig(map[string]string{"noip": v}).NoIP; got != "1" {
			t.Errorf("noip=%q 归一化为 %q，期望 1", v, got)
		}
	}
	for _, v := range []string{"", "0", "false", "off"} {
		if got := ParseConfig(map[string]string{"noip": v}).NoIP; got != "" {
			t.Errorf("noip=%q 归一化为 %q，期望空", v, got)
		}
	}
}

// 中文按 UTF-8 占 3 字节：30000 个汉字远超 32KB，必须按字节上限截断且不切坏 rune。
func TestRenderByteCap(t *testing.T) {
	long := strings.Repeat("汉", 20000) // 60000 字节
	_, desp, truncated := render(adapter.Message{Title: "标题", Content: long})
	if !truncated {
		t.Fatal("超长中文正文应标记截断")
	}
	if len(desp) > maxDespBytes {
		t.Fatalf("desp %d 字节，超过上限 %d", len(desp), maxDespBytes)
	}
	if !utf8.ValidString(desp) {
		t.Fatal("截断后出现非法 UTF-8")
	}
	if !strings.HasSuffix(desp, "…（内容已截断）") {
		t.Fatalf("缺少截断标记: %q", desp[len(desp)-40:])
	}

	// 刚好在上限内的中文不被截断
	ok := strings.Repeat("汉", 9999) // 29997 字节
	_, desp2, tr2 := render(adapter.Message{Title: "标题", Content: ok})
	if tr2 || desp2 != ok {
		t.Fatalf("上限内正文被改动: truncated=%v len=%d", tr2, len(desp2))
	}
}
