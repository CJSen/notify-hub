package provider_demo

import (
	"context"
	"net/http"
	"strings"
	"time"

	"notifyhub/internal/adapter"
)

// POST /probe → 保存前探测 webhook 是否可达。
// 只做一次 GET，不发送真实消息，因此不会污染对方的业务数据。
type probeReq struct {
	URL string `json:"url"`
}

func (p *Plugin) handleProbe(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b probeReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	u := strings.TrimSpace(b.URL)
	if err := Validate(Config{URL: u}); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, "地址无法解析："+err.Error())
		return
	}
	resp, err := p.sender.client().Do(req)
	cost := time.Since(start).Milliseconds()
	if err != nil {
		kit.Fail(w, http.StatusBadGateway, "连接失败："+err.Error())
		return
	}
	_ = resp.Body.Close()

	kit.OK(w, map[string]any{
		"status":     resp.StatusCode,
		"latency_ms": cost,
		"reachable":  resp.StatusCode < 500,
	})
}

// POST /send-test → 用当前表单里的配置直接发一条，用于保存前验证。
// 与 /probe 的区别：probe 只探测可达性，这里会真实投递一条消息。
type sendTestReq struct {
	URL       string `json:"url"`
	AuthToken string `json:"auth_token"`
	Text      string `json:"text"`
}

func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b sendTestReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	url := strings.TrimSpace(b.URL)
	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · 示例渠道"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cfg := map[string]string{"webhook_url": url, "auth_token": strings.TrimSpace(b.AuthToken)}
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	if err != nil {
		kit.Audit(r.Context(), "webui", "provider_demo.send.test", p.meta.ChannelType, url, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "provider_demo.send.test", p.meta.ChannelType, url, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}
