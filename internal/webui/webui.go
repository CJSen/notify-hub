// Package webui 把前端静态资源内嵌进二进制，实现单文件部署。
// 前端为原生 JS（无构建步骤），路由完全在客户端：
// /assets/* 映射到内嵌文件，其余路径一律回落 index.html。
package webui

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed dist
var embedded embed.FS

const (
	assetPrefix = "/assets/"
	// DocsPrefix 是内嵌文档站的挂载前缀（/docs/index.html、/docs/platforms/*.html）。
	// 文档是纯静态 HTML，自身没有跳登录页的能力，因此这里只负责吐文件，
	// 登录校验由挂载方（cmd/notify-hub）用 admin.PageGuard 包一层完成。
	DocsPrefix = "/docs/"
)

// FS 返回以 dist 为根的文件系统。
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("webui: 内嵌资源缺失: " + err.Error())
	}
	return sub
}

// Handler 返回控制台的静态资源处理器。
//   - /assets/*  内嵌文件，带 ETag；no-cache 表示每次都用 ETag 校验（命中 304 仍省流量），
//     避免升级后浏览器沿用旧缓存长达 1 小时
//   - 其他路径   index.html，禁止缓存，保证升级即时生效
//
// 文档站不在其中，见 DocsHandler。
func Handler() http.Handler {
	sub := FS()
	etags := buildETags(sub)

	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic("webui: index.html 缺失")
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowGet(w, r) {
			return
		}
		// 资源缺失一律回落控制台入口，保住客户端路由。
		if name, ok := strings.CutPrefix(r.URL.Path, assetPrefix); ok &&
			name != "" && !strings.Contains(name, "..") {
			if serveFile(w, r, sub, name, etags) {
				return
			}
		}
		serveIndex(w, r, index)
	})
}

// DocsHandler 返回 /docs/* 的静态文档处理器。
// 缺页直接 404（不回落控制台首页，避免把 SPA 当成文档吐出去）。
//
// 平台文档随插件走（<插件>/webui/docs.html），但对外 URL 保持
// /docs/platforms/<name>.html 不变，站点导航、正文互链和前端文档浮层都不用改。
// webui 包不依赖 provider 包，所以由挂载方注入 resolve 来取插件资源：
// resolve 返回 (内容, true) 即命中，否则按缺页处理。
func DocsHandler(resolve func(name string) ([]byte, bool)) http.Handler {
	sub := FS()
	etags := buildETags(sub)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowGet(w, r) {
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, DocsPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if name == "" {
			http.Redirect(w, r, DocsPrefix+"index.html", http.StatusFound)
			return
		}
		if strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		// 内嵌站点资源（index.html / docs.css / docs.js / i18n.js）优先。
		if serveFile(w, r, sub, "docs/"+name, etags) {
			return
		}
		// 平台文档已不在 dist 里，命名形如 platforms/<插件名>.html 时问插件要。
		if plugin, ok := strings.CutPrefix(name, "platforms/"); ok {
			if plugin, ok := strings.CutSuffix(plugin, ".html"); ok && plugin != "" &&
				!strings.ContainsAny(plugin, `/\`) && resolve != nil {
				if data, ok := resolve(plugin); ok {
					serveHTML(w, r, "docs.html", data)
					return
				}
			}
		}
		http.NotFound(w, r)
	})
}

func allowGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

// serveFile 直接写出内嵌文件（带 ETag，命中 304 时提前返回 true）。
// 返回 false 表示没有这个可直出的文件，由调用方决定回落还是 404。
// FileServer 会把 /xxx/index.html 301 到 /xxx/，文档入口是直链，
// 这里绕过它，避免多一跳跳转。
func serveFile(w http.ResponseWriter, r *http.Request, sub fs.FS, name string, etags map[string]string) bool {
	f, err := sub.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if st, serr := f.Stat(); serr != nil || st.IsDir() {
		return false
	}
	if et, ok := etags[name]; ok {
		w.Header().Set("ETag", et)
		w.Header().Set("Cache-Control", "no-cache")
		if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, et) {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
	}
	body, rerr := fs.ReadFile(sub, name)
	if rerr != nil {
		return false
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	return true
}

// buildETags 生成资源指纹：大小 + 修改时间，够用且无需构建期生成。
func buildETags(sub fs.FS) map[string]string {
	etags := make(map[string]string, 8)
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		etags[p] = `"` + strconv.FormatInt(info.ModTime().UnixNano(), 36) +
			"-" + strconv.FormatInt(info.Size(), 36) + `"`
		return nil
	})
	return etags
}

func serveIndex(w http.ResponseWriter, r *http.Request, body []byte) {
	serveHTML(w, r, "index.html", body)
}

// serveHTML 直出内存里的 HTML。控制台入口与插件文档都没有稳定的 ModTime，
// 一律 no-store：升级后立即生效，不给浏览器留旧页。
func serveHTML(w http.ResponseWriter, r *http.Request, name string, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
