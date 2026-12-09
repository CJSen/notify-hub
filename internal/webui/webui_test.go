package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesEmbeddedDocs(t *testing.T) {
	h := Handler()
	cases := []struct {
		path string
		want string
	}{
		{"/docs/index.html", "notify-hub 文档"},
		{"/docs/platforms/qq.html", "接入 QQ 机器人"},
		{"/docs/platforms/telegram.html", "接入 Telegram"},
		{"/docs/platforms/dingtalk.html", "接入钉钉"},
		{"/docs/platforms/feishu_bot.html", "接入飞书 Bot"},
		{"/docs/platforms/discord.html", "接入 Discord"},
		{"/docs/platforms/slack.html", "接入 Slack"},
		{"/docs/platforms/email_smtp.html", "接入邮箱 SMTP"},
		{"/docs/platforms/provider_demo.html", "示例渠道"},
		{"/docs/docs.js", "doc-nav"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rr.Code)
			}
			if !strings.Contains(rr.Body.String(), tc.want) {
				t.Fatalf("body does not contain %q", tc.want)
			}
		})
	}

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/docs/", nil))
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/docs/index.html" {
		t.Fatalf("/docs/ redirect = %d %q", rr.Code, rr.Header().Get("Location"))
	}

	// 未匹配路径照旧回落到控制台首页。
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/admin/providers/qq/", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<div id=\"root\">") {
		t.Fatalf("SPA fallback = %d, body head %q", rr.Code, rr.Body.String()[:80])
	}
}
