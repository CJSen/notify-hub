package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 文档站是独立的处理器（由挂载方加登录校验），这里只验证内嵌站点资源能正确吐出。
// 平台文档不在 dist 里了，见 TestDocsHandlerResolvesPluginDocs。
func TestDocsHandlerServesEmbeddedDocs(t *testing.T) {
	h := DocsHandler(nil)
	cases := []struct {
		path string
		want string
	}{
		{"/docs/index.html", "notify-hub 文档"},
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

	// 首页保留英文正文块，语言状态与控制台共用 localStorage.nh_lang。
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/docs/index.html", nil))
	if body := rr.Body.String(); !strings.Contains(body, `data-doc-lang="en"`) ||
		!strings.Contains(body, "Get started in 30 seconds") {
		t.Fatal("index.html 缺少英文正文块")
	}
}

// 平台文档随插件走：URL 仍是 /docs/platforms/<name>.html，内容由注入的 resolver 提供。
func TestDocsHandlerResolvesPluginDocs(t *testing.T) {
	plugin := []byte(`<!doctype html><html><body><h1>接入 QQ 机器人</h1>` +
		`<section data-doc-lang="zh">中文</section><section data-doc-lang="en" hidden>EN</section></body></html>`)
	h := DocsHandler(func(name string) ([]byte, bool) {
		if name == "qq" {
			return plugin, true
		}
		return nil, false
	})

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/docs/platforms/qq.html", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "接入 QQ 机器人") {
		t.Fatal("resolver 内容未被吐出")
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
}

// 没有一个能兜底的宽松路径：缺页必须 404，否则 /docs 会变成第二个 SPA 入口。
func TestDocsHandlerMissingPageIs404(t *testing.T) {
	called := 0
	h := DocsHandler(func(string) ([]byte, bool) { called++; return nil, false })
	for _, p := range []string{
		"/docs/nope.html",
		"/docs/platforms/nope.html",  // resolver 未命中
		"/docs/platforms/.html",      // 名字为空
		"/docs/platforms/a/b.html",   // 多级路径
		"/docs/platforms/qq.js",      // 只认 .html
		"/docs/../internal/webui.go", // 穿越
		"/",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", p, rr.Code)
		}
	}

	// 只有 platforms/<name>.html 这一种形态才会去问插件，其余资源不进 resolver。
	before := called
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/docs/docs.css", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("/docs/docs.css = %d, want 200", rr.Code)
	}
	if called != before {
		t.Fatalf("非平台文档路径不应调用 resolver（called %d -> %d）", before, called)
	}

	// resolver 为 nil 时同样安全降级。
	rr = httptest.NewRecorder()
	DocsHandler(nil).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/docs/platforms/qq.html", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("nil resolver = %d, want 404", rr.Code)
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
