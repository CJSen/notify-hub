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

const assetPrefix = "/assets/"

// FS 返回以 dist 为根的文件系统。
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("webui: 内嵌资源缺失: " + err.Error())
	}
	return sub
}

// Handler 返回整个站点的静态资源处理器。
//   - /assets/*  内嵌文件，带 ETag；no-cache 表示每次都用 ETag 校验（命中 304 仍省流量），
//     避免升级后浏览器沿用旧缓存长达 1 小时
//   - 其他路径   index.html，禁止缓存，保证升级即时生效
func Handler() http.Handler {
	sub := FS()
	fileServer := http.FileServer(http.FS(sub))

	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic("webui: index.html 缺失")
	}

	// 资源指纹：大小 + 修改时间，够用且无需构建期生成。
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

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(r.URL.Path, assetPrefix)
		if name == r.URL.Path || name == "" || strings.Contains(name, "..") {
			serveIndex(w, r, index)
			return
		}

		f, err := sub.Open(name)
		if err != nil {
			serveIndex(w, r, index)
			return
		}
		defer func() { _ = f.Close() }()
		if st, serr := f.Stat(); serr != nil || st.IsDir() {
			serveIndex(w, r, index)
			return
		}

		if et, ok := etags[name]; ok {
			w.Header().Set("ETag", et)
			w.Header().Set("Cache-Control", "no-cache")
			if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, et) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		http.StripPrefix(assetPrefix, fileServer).ServeHTTP(w, r)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(body))
}
