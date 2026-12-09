package admin

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"notifyhub/internal/store"
)

// docsProvider 是一个带内嵌资源的最小 AdminProvider，用来验证列表里 docs 字段的取值。
type docsProvider struct {
	fakeProvider
	fsys fstest.MapFS
}

func (d *docsProvider) WebUI() fs.FS { return d.fsys }

// 前端按 admin_ui + docs 决定要不要给「接入文档」入口；
// 字段名或取值错了不会报错，只会静默少一个入口，所以这里卡住。
func TestProviderListReportsDocs(t *testing.T) {
	withDocs := &docsProvider{
		fakeProvider: fakeProvider{name: "withdocs"},
		fsys: fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("<html>ui</html>")},
			"docs.html":  &fstest.MapFile{Data: []byte("<html>doc</html>")},
		},
	}
	noDocs := &docsProvider{
		fakeProvider: fakeProvider{name: "nodocs"},
		fsys:         fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ui</html>")}},
	}
	s := newRouteTestServer(t, withDocs, noDocs)

	rr := httptest.NewRecorder()
	s.handleProviderList(rr, httptest.NewRequest(http.MethodGet, "/admin/api/providers", nil), store.Session{})

	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Providers []providerView `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if !body.OK {
		t.Fatalf("ok = false: %s", rr.Body.String())
	}

	got := map[string]providerView{}
	for _, p := range body.Data.Providers {
		got[p.Name] = p
	}
	if v, ok := got["withdocs"]; !ok || !v.Docs || !v.AdminUI {
		t.Errorf("withdocs: docs/admin_ui = %v/%v, want true/true", v.Docs, v.AdminUI)
	}
	if v, ok := got["nodocs"]; !ok || v.Docs || !v.AdminUI {
		t.Errorf("nodocs: docs/admin_ui = %v/%v, want false/true", v.Docs, v.AdminUI)
	}
}
