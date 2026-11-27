package admin

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"notifyhub/internal/provider/contract"
	"notifyhub/internal/provider/registry"
)

// fakeProvider 只实现用于路由挂载测试的最小 Provider。
type fakeProvider struct {
	name   string
	routes func(contract.Router)
}

func (f *fakeProvider) Name() string                { return f.name }
func (f *fakeProvider) Metadata() contract.Metadata { return contract.Metadata{Name: f.name} }
func (f *fakeProvider) Init(context.Context) error  { return nil }
func (f *fakeProvider) Close() error                { return nil }
func (f *fakeProvider) WebUI() fs.FS                { return nil }

func (f *fakeProvider) RegisterRoutes(r contract.Router) {
	if f.routes != nil {
		f.routes(r)
	}
}

func newRouteTestServer(t *testing.T, ps ...contract.Provider) *Server {
	t.Helper()
	reg := registry.New()
	for _, p := range ps {
		if err := reg.Register(p); err != nil {
			t.Fatalf("注册 Provider %s 失败: %v", p.Name(), err)
		}
	}
	return &Server{providers: reg, log: slog.Default()}
}

func TestSplitRoute(t *testing.T) {
	cases := []struct {
		in     string
		method string
		rel    string
		ok     bool
	}{
		{"GET /discover/{id}", "GET", "/discover/{id}", true},
		{"post /x", "POST", "/x", true},
		{"  PUT   /y  ", "PUT", "/y", true},
		{"/x", "", "", false},    // 无方法：必须拒绝，否则 ServeMux 不做方法限制
		{"", "", "", false},      // 空串
		{"GET", "", "", false},   // 只有方法
		{"GET x", "", "", false}, // 相对路径未以 / 开头
	}
	for _, c := range cases {
		m, r, ok := splitRoute(c.in)
		if m != c.method || r != c.rel || ok != c.ok {
			t.Errorf("splitRoute(%q) = (%q, %q, %v)，期望 (%q, %q, %v)",
				c.in, m, r, ok, c.method, c.rel, c.ok)
		}
	}
}

func TestMountProvidersRejectsMethodlessRoute(t *testing.T) {
	p := &fakeProvider{name: "bad", routes: func(r contract.Router) {
		r.HandleFunc("/no-method", func(http.ResponseWriter, *http.Request) {})
	}}
	s := newRouteTestServer(t, p)

	err := s.MountProviders()
	if err == nil {
		t.Fatal("缺少 HTTP 方法的路由应返回错误，实际为 nil")
	}
	if !strings.Contains(err.Error(), "必须显式带 HTTP 方法") {
		t.Fatalf("错误信息未提示方法要求: %v", err)
	}
	if s.registered["/admin/api/providers/bad/no-method"] {
		t.Fatal("非法路由不应被挂载")
	}
}

func TestMountProvidersRegistersBothNamespaces(t *testing.T) {
	p := &fakeProvider{name: "ok", routes: func(r contract.Router) {
		r.HandleFunc("POST /ping", func(http.ResponseWriter, *http.Request) {})
	}}
	s := newRouteTestServer(t, p)

	if err := s.MountProviders(); err != nil {
		t.Fatalf("MountProviders 失败: %v", err)
	}
	for _, want := range []string{
		"POST /admin/api/providers/ok/ping",
		"POST /admin/api/ok/ping",
	} {
		if !s.registered[want] {
			t.Errorf("路由未注册: %s", want)
		}
	}
}
