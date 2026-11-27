package provider_demo

import (
	"net/http"
	"strings"
	"time"
)

// POST /probe → 保存前探测 webhook 是否可达。
// 只做一次 HEAD/GET，不发送真实消息，因此不会污染对方的业务数据。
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
	if err := p.sender.Validate(map[string]string{"webhook_url": u}); err != nil {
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
