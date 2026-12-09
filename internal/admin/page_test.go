package admin

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notifyhub/internal/store"
)

func newGuardTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.Migrate(dbPath); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Server{st: st, log: slog.Default()}, st
}

func createSession(t *testing.T, st *store.Store, id string, ttl time.Duration) {
	t.Helper()
	if err := st.CreateSession(context.Background(), store.Session{
		ID: id, ExpiresAt: time.Now().Add(ttl).Unix(), CreatedAt: time.Now().Unix(),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
}

// 文档站、插件管理页这类静态页面必须在服务端拦登录，未登录不能拿到正文。
func TestPageGuardRedirectsAnonymous(t *testing.T) {
	s, st := newGuardTestServer(t)
	page := s.PageGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret-doc"))
	}))

	req := httptest.NewRequest(http.MethodGet, "/docs/index.html", nil)
	rr := httptest.NewRecorder()
	page.ServeHTTP(rr, req)
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/" {
		t.Fatalf("未登录访问 = %d %q，期望 302 /", rr.Code, rr.Header().Get("Location"))
	}
	if strings.Contains(rr.Body.String(), "secret-doc") {
		t.Fatal("未登录不应拿到页面正文")
	}

	// 过期会话同样拦住。
	createSession(t, st, "stale", -time.Hour)
	req = httptest.NewRequest(http.MethodGet, "/docs/index.html", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "stale"})
	rr = httptest.NewRecorder()
	page.ServeHTTP(rr, req)
	if rr.Code != http.StatusFound {
		t.Fatalf("过期会话 = %d，期望 302", rr.Code)
	}

	// 有效会话放行。
	createSession(t, st, "good", time.Hour)
	req = httptest.NewRequest(http.MethodGet, "/docs/index.html", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "good"})
	rr = httptest.NewRecorder()
	page.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "secret-doc") {
		t.Fatalf("已登录 = %d，期望 200 且带正文", rr.Code)
	}
}

// 登出不依赖 CSRF：伪造登出的代价只是被踢下线，而 CSRF 校验失败会让会话留在服务端。
func TestLogoutWorksWithoutCSRFHeader(t *testing.T) {
	s, st := newGuardTestServer(t)
	createSession(t, st, "s1", time.Hour)

	req := httptest.NewRequest(http.MethodPost, "/admin/api/logout", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "s1"})
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("退出 = %d %s，期望 200", rr.Code, rr.Body.String())
	}
	if _, err := st.GetSession(context.Background(), "s1"); err == nil {
		t.Fatal("会话未被删除")
	}

	// 两种 Secure 属性各发一次，避免属性不匹配导致 cookie 删不掉。
	var sessDel, csrfDel int
	for _, c := range rr.Result().Cookies() {
		if c.Value != "" || c.MaxAge >= 0 {
			continue
		}
		switch c.Name {
		case sessionCookie:
			sessDel++
		case csrfCookie:
			csrfDel++
		}
	}
	if sessDel < 2 || csrfDel < 2 {
		t.Fatalf("删除指令不足: nh_sess=%d nh_csrf=%d", sessDel, csrfDel)
	}
}

// 写操作仍要 CSRF；Origin 只比主机名，反代补端口或换 scheme 不该被误判。
func TestCSRFOriginSameHost(t *testing.T) {
	s, _ := newGuardTestServer(t)
	cases := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{"同源", "https://nh.example.com", "nh.example.com", true},
		{"反代补端口", "https://nh.example.com", "nh.example.com:8443", true},
		{"内网转发主机名不变", "http://127.0.0.1:8080", "127.0.0.1:9090", true},
		{"跨站", "https://evil.example.com", "nh.example.com", false},
		{"无 Origin（脚本客户端）", "", "nh.example.com", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/admin/api/channels", nil)
			req.Host = c.host
			req.AddCookie(&http.Cookie{Name: csrfCookie, Value: "tok"})
			req.Header.Set(csrfHeader, "tok")
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			if got := s.checkCSRF(req); got != c.want {
				t.Fatalf("checkCSRF = %v，期望 %v", got, c.want)
			}
		})
	}
}
