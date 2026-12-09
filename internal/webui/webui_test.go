package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 文档站是独立的处理器（由挂载方加登录校验），这里只验证文件能正确吐出。
func TestDocsHandlerServesEmbeddedDocs(t *testing.T) {
	h := DocsHandler()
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
		{"/docs/i18n.js", "NH_I18N_ADD"},
		{"/docs/docs.css", "data-doc-lang"},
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

	// 每篇文档都带英文正文块，语言状态与控制台共用 localStorage.nh_lang。
	english := map[string]string{
		"/docs/index.html":                   "Get started in 30 seconds",
		"/docs/platforms/qq.html":            "Connect a QQ bot",
		"/docs/platforms/telegram.html":      "Connect Telegram",
		"/docs/platforms/dingtalk.html":      "Connect DingTalk",
		"/docs/platforms/feishu_bot.html":    "Connect a Feishu bot",
		"/docs/platforms/discord.html":       "Connect Discord",
		"/docs/platforms/slack.html":         "Connect Slack",
		"/docs/platforms/email_smtp.html":    "Connect email (SMTP)",
		"/docs/platforms/provider_demo.html": "Example channel",
	}
	for path, want := range english {
		t.Run("en "+path, func(t *testing.T) {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
			body := rr.Body.String()
			if !strings.Contains(body, `data-doc-lang="en"`) {
				t.Fatal("missing English content block")
			}
			if !strings.Contains(body, want) {
				t.Fatalf("body does not contain %q", want)
			}
		})
	}
}

// 文档站缺页必须 404：回落到控制台首页会让 /docs 变成第二个 SPA 入口。
func TestDocsHandlerMissingPageIs404(t *testing.T) {
	h := DocsHandler()
	for _, p := range []string{"/docs/nope.html", "/docs/platforms/nope.html", "/docs/../index.html", "/"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", p, rr.Code)
		}
	}
}

// 控制台处理器不再直接暴露文档：文档走 DocsHandler，加不加登录校验由挂载方决定。
func TestHandlerFallbackToSPA(t *testing.T) {
	h := Handler()
	for _, p := range []string{"/", "/channels", "/admin/providers/qq/", "/docs/platforms/qq.html"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<div id=\"root\">") {
			t.Fatalf("%s 未回落到控制台入口: %d", p, rr.Code)
		}
	}

	// 静态资源仍按内嵌文件直出。
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "admin/api") {
		t.Fatalf("/assets/app.js = %d", rr.Code)
	}
}
