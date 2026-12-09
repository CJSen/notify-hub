package admin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/engine"
	"notifyhub/internal/model"
	"notifyhub/internal/probe"
	"notifyhub/internal/provider/contract"
	"notifyhub/internal/provider/registry"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
)

const (
	sessionCookie = "nh_sess"
	csrfCookie    = "nh_csrf"
	csrfHeader    = "X-CSRF-Token"
	sessionTTL    = 24 * time.Hour
	renewBefore   = 12 * time.Hour
	maxBody       = 1 << 20

	// ProviderUIPrefix 是插件独立管理页面的挂载前缀。
	ProviderUIPrefix = "/admin/providers/"
)

// Server 提供 WebUI 的管理 API（/admin/api）与插件管理页面（/admin/providers）。
type Server struct {
	st        *store.Store
	eng       *engine.Engine
	kr        *secret.Keyring
	log       *slog.Logger
	probe     *probe.Runner
	providers *registry.Registry
	dataDir   string
	version   string
	started   time.Time
	trustFwd  bool

	loginMu sync.Mutex
	login   map[string]*loginEntry

	buildOnce  sync.Once
	mux        *http.ServeMux
	registered map[string]bool // 已注册的 "METHOD path"，用于避免与公共路由冲突
}

type loginEntry struct {
	fails    int
	firstAt  time.Time
	lockTill time.Time
}

func New(st *store.Store, eng *engine.Engine, kr *secret.Keyring, log *slog.Logger, pr *probe.Runner,
	providers *registry.Registry, dataDir, version string, trustForward bool) *Server {
	return &Server{
		st: st, eng: eng, kr: kr, log: log, probe: pr, providers: providers,
		dataDir: dataDir, version: version,
		started: time.Now(), trustFwd: trustForward, login: map[string]*loginEntry{},
	}
}

// Handler 返回挂载在 /admin/api 下的路由（含插件注册的管理 API）。
func (s *Server) Handler() http.Handler {
	s.build()
	return s.recoverMW(s.mux)
}

func (s *Server) build() {
	s.buildOnce.Do(func() {
		s.mux = http.NewServeMux()
		s.registered = map[string]bool{}
		s.routes()
	})
}

func (s *Server) routes() {
	s.handle("GET /admin/api/bootstrap", s.handleBootstrap)
	s.handle("POST /admin/api/setup", s.handleSetup)
	s.handle("POST /admin/api/login", s.handleLogin)

	// 登出只校验会话、不校验 CSRF：CSRF 失败会让登出静默失灵，反而留下活会话。
	s.handleSession("POST /admin/api/logout", s.handleLogout)
	s.handleAuth("GET /admin/api/me", s.handleMe)
	s.handleAuth("POST /admin/api/password", s.handleChangePassword)
	s.handleAuth("GET /admin/api/health", s.handleHealth)
	s.handleAuth("GET /admin/api/overview", s.handleOverview)

	// 已注册 Provider 的元数据：主 WebUI 据此生成渠道入口，无需手工维护导航。
	s.handleAuth("GET /admin/api/providers", s.handleProviderList)

	s.handleAuth("GET /admin/api/channels", s.handleChannelList)
	s.handleAuth("POST /admin/api/channels", s.handleChannelCreate)
	s.handleAuth("GET /admin/api/channels/{id}", s.handleChannelGet)
	s.handleAuth("PUT /admin/api/channels/{id}", s.handleChannelUpdate)
	s.handleAuth("DELETE /admin/api/channels/{id}", s.handleChannelDelete)
	s.handleAuth("POST /admin/api/channels/{id}/enabled", s.handleChannelEnabled)
	s.handleAuth("POST /admin/api/channels/{id}/test", s.handleChannelTest)
	s.handleAuth("GET /admin/api/names/check", s.handleNameCheck)

	s.handleAuth("GET /admin/api/groups", s.handleGroupList)
	s.handleAuth("POST /admin/api/groups", s.handleGroupCreate)
	s.handleAuth("PUT /admin/api/groups/{id}", s.handleGroupUpdate)
	s.handleAuth("DELETE /admin/api/groups/{id}", s.handleGroupDelete)

	s.handleAuth("GET /admin/api/fallback", s.handleFallbackGet)
	s.handleAuth("PUT /admin/api/fallback", s.handleFallbackSave)
	s.handleAuth("POST /admin/api/fallback/probe", s.handleProbeNow)
	s.handleAuth("GET /admin/api/fallback/probes", s.handleProbeHistory)

	s.handleAuth("GET /admin/api/messages", s.handleMessageList)
	s.handleAuth("GET /admin/api/messages/export.csv", s.handleMessageExport)
	s.handleAuth("GET /admin/api/messages/{id}", s.handleMessageGet)
	s.handleAuth("POST /admin/api/messages/{id}/retry", s.handleMessageRetry)

	s.handleAuth("GET /admin/api/settings", s.handleSettingsGet)
	s.handleAuth("PUT /admin/api/settings", s.handleSettingsSave)
	s.handleAuth("GET /admin/api/token", s.handleTokenGet)
	s.handleAuth("POST /admin/api/token/reveal", s.handleTokenReveal)
	s.handleAuth("POST /admin/api/token/reset", s.handleTokenReset)
	s.handleAuth("GET /admin/api/audit", s.handleAuditList)

	s.handle("/admin/api/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, http.StatusNotFound, "接口不存在")
	})
}

// handle 注册无需登录的公共接口。
func (s *Server) handle(pattern string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
	s.registered[pattern] = true
}

// handleAuth 注册需要会话 + CSRF 的接口。
func (s *Server) handleAuth(pattern string, h func(http.ResponseWriter, *http.Request, store.Session)) {
	s.mux.HandleFunc(pattern, s.authed(h))
	s.registered[pattern] = true
}

// handleSession 注册只校验会话、不校验 CSRF 的接口。
// 适用于登出这类幂等操作：伪造登出的后果只是把用户踢下线，
// 不值得为了防它而在 CSRF 校验失败时把会话留在服务端。
func (s *Server) handleSession(pattern string, h func(http.ResponseWriter, *http.Request, store.Session)) {
	s.mux.HandleFunc(pattern, s.guard(h, false))
	s.registered[pattern] = true
}

// MountProviders 遍历 Registry，把实现了 AdminProvider 的插件管理 API 挂载到
//
//	/admin/api/providers/<name>/*（规范命名空间）
//	/admin/api/<name>/*（短前缀，兼容旧版前端与脚本）
//
// 两者都经过统一的会话 + CSRF 校验。必须在 Registry 填充完成后调用一次。
// 任一插件声明了非法路由（例如缺少 HTTP 方法）都返回 error，由调用方中止启动。
func (s *Server) MountProviders() error {
	s.build()
	var errs []error
	for _, p := range s.providers.All() {
		ap, ok := p.(contract.AdminProvider)
		if !ok {
			continue
		}
		ap.RegisterRoutes(&providerRouter{s: s, name: p.Name(), errs: &errs})
	}
	return errors.Join(errs...)
}

// providerRouter 把插件声明的相对路由展开到两个命名空间。
type providerRouter struct {
	s    *Server
	name string
	errs *[]error
}

func (r *providerRouter) HandleFunc(pattern string, h http.HandlerFunc) {
	method, rel, ok := splitRoute(pattern)
	if !ok {
		*r.errs = append(*r.errs, fmt.Errorf(
			"provider %s: 路由 %q 非法，必须显式带 HTTP 方法（如 \"POST /discover/start\"）",
			r.name, pattern))
		return
	}
	wrapped := r.s.authed(func(w http.ResponseWriter, req *http.Request, _ store.Session) {
		h(w, req)
	})
	canonical := method + " /admin/api/providers/" + r.name + rel
	if !r.s.registered[canonical] {
		r.s.mux.HandleFunc(canonical, wrapped)
		r.s.registered[canonical] = true
	}
	// 兼容短前缀；与公共路由冲突时以公共路由为准（规范命名空间仍然可用）。
	legacy := method + " /admin/api/" + r.name + rel
	if !r.s.registered[legacy] {
		r.s.mux.HandleFunc(legacy, wrapped)
		r.s.registered[legacy] = true
	}
}

// splitRoute 拆出 "GET /discover/{id}" 的方法与相对路径。
// 方法必须显式给出：ServeMux 把 " /path" 解析为空方法，等于不限制方法，
// 会让状态变更接口被任意 HTTP 方法命中，因此在注册期直接拒绝。
func splitRoute(pattern string) (method, rel string, ok bool) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return "", "", false
	}
	m, p, found := strings.Cut(pattern, " ")
	if !found {
		return "", "", false
	}
	method = strings.ToUpper(strings.TrimSpace(m))
	rel = strings.TrimSpace(p)
	if method == "" || !strings.HasPrefix(rel, "/") {
		return "", "", false
	}
	return method, rel, true
}

// --- 插件元数据 ---

type providerView struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	ShortName   string `json:"short_name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Category    string `json:"category"`
	AdminUI     bool   `json:"admin_ui"`
	Docs        bool   `json:"docs"`
	Sender      bool   `json:"sender"`
	ChannelType string `json:"channel_type"`
	AdminURL    string `json:"admin_url"`
}

func (s *Server) handleProviderList(w http.ResponseWriter, r *http.Request, _ store.Session) {
	// 展示字段按 ?lang= 选语言，缺省为中文原文。
	// 翻译只在这里发生一次：前端拿到的就是成品，直接展示，不再查词表。
	lang := r.URL.Query().Get("lang")
	out := make([]providerView, 0, s.providers.Len())
	for _, p := range s.providers.All() {
		m := p.Metadata().Localized(lang)
		if m.Name == "" {
			m.Name = p.Name()
		}
		v := providerView{
			Name: m.Name, DisplayName: m.DisplayName, ShortName: m.ShortName,
			Description: m.Description, Version: m.Version, Category: m.Category,
		}
		if v.DisplayName == "" {
			v.DisplayName = m.Name
		}
		if v.ShortName == "" {
			v.ShortName = v.DisplayName
		}
		if sp, ok := p.(contract.SenderProvider); ok && sp.Sender() != nil {
			v.Sender = true
			v.ChannelType = sp.Sender().Type()
		}
		if _, ok := p.(contract.AdminProvider); ok {
			v.AdminUI = true
			v.AdminURL = ProviderUIPrefix + p.Name() + "/"
		}
		// 文档随插件走：前端据此决定要不要给「接入文档」入口，
		// 否则插件没带 docs.html 时点进去只会得到 404。
		v.Docs = contract.HasPluginDocs(p)
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	s.ok(w, map[string]any{"providers": out})
}

// ProviderUIHandler 提供 /admin/providers/<name>/ 的静态页面，
// 资源来自各插件内嵌的 webui/，缺失的路径回落到该插件的 index.html（单页路由）。
func (s *Server) ProviderUIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name, file := splitProviderPath(r.URL.Path)
		if name == "" {
			http.NotFound(w, r)
			return
		}
		p, ok := s.providers.Get(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		ap, ok := p.(contract.AdminProvider)
		if !ok {
			http.NotFound(w, r)
			return
		}
		fsys := ap.WebUI()
		if fsys == nil {
			http.NotFound(w, r)
			return
		}

		clean := strings.TrimPrefix(path.Clean("/"+file), "/")
		if clean == "." || clean == "" {
			clean = "index.html"
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")

		data, err := fs.ReadFile(fsys, clean)
		if err == nil {
			writeAsset(w, r, clean, data)
			return
		}
		// 静态资源缺失直接 404，避免把 HTML 当成 JS 返回；
		// 其余路径交给单页入口（支持插件内部的客户端路由）。
		if hasAssetExt(clean) {
			http.NotFound(w, r)
			return
		}
		index, ierr := fs.ReadFile(fsys, "index.html")
		if ierr != nil {
			http.NotFound(w, r)
			return
		}
		writeAsset(w, r, "index.html", index)
	})
}

// writeAsset 输出内嵌静态资源：MIME 按扩展名判定，带 ETag 支持 304。
func writeAsset(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func splitProviderPath(p string) (name, file string) {
	rest := strings.TrimPrefix(p, ProviderUIPrefix)
	if rest == p || rest == "" {
		return "", ""
	}
	name, file, _ = strings.Cut(rest, "/")
	return name, file
}

func hasAssetExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".js", ".mjs", ".css", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp",
		".ico", ".json", ".map", ".woff", ".woff2", ".ttf", ".txt":
		return true
	}
	return false
}

// Kit 把公共管理能力暴露给插件（认证、响应、审计）。
func (s *Server) Kit() contract.AdminKit {
	return contract.AdminKit{
		Guard: func(h http.HandlerFunc) http.HandlerFunc {
			return s.authed(func(w http.ResponseWriter, r *http.Request, _ store.Session) { h(w, r) })
		},
		OK:         s.ok,
		Fail:       s.fail,
		DecodeJSON: decodeJSON,
		Audit:      s.audit,
		ClientIP:   s.clientIP,
	}
}

func (s *Server) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("管理 API panic", "panic", rec, "path", r.URL.Path)
				s.fail(w, http.StatusInternalServerError, "内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// authed 做会话校验 + CSRF 校验（BR-10-08）。
func (s *Server) authed(h func(http.ResponseWriter, *http.Request, store.Session)) http.HandlerFunc {
	return s.guard(h, true)
}

// guard 组装会话校验，needCSRF 决定是否额外校验 CSRF（仅对非 GET 生效）。
func (s *Server) guard(h func(http.ResponseWriter, *http.Request, store.Session), needCSRF bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.currentSession(w, r)
		if !ok {
			s.fail(w, http.StatusUnauthorized, "登录已失效，请重新登录")
			return
		}
		if needCSRF && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.checkCSRF(r) {
				s.fail(w, http.StatusForbidden, "CSRF 校验失败，请刷新页面重试")
				return
			}
		}
		h(w, r, sess)
	}
}

// PageGuard 给静态页面（文档站、插件管理页）套登录校验。
// 这些页面是纯静态 HTML，自身无法跳登录页；不校验就等于把页面白送出去。
// 未登录时重定向到控制台根路径，前端会渲染登录页。
func (s *Server) PageGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.currentSession(w, r); !ok {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) currentSession(w http.ResponseWriter, r *http.Request) (store.Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return store.Session{}, false
	}
	sess, err := s.st.GetSession(r.Context(), c.Value)
	if err != nil || sess.ExpiresAt < time.Now().Unix() {
		return store.Session{}, false
	}
	if sess.ExpiresAt-time.Now().Unix() < int64(renewBefore.Seconds()) {
		exp := time.Now().Add(sessionTTL)
		_ = s.st.TouchSession(r.Context(), sess.ID, exp.Unix())
		s.setCookie(w, r, sessionCookie, sess.ID, exp, true)
	}
	return sess, true
}

func (s *Server) checkCSRF(r *http.Request) bool {
	c, err := r.Cookie(csrfCookie)
	if err != nil || c.Value == "" {
		return false
	}
	h := r.Header.Get(csrfHeader)
	if h == "" || subtle.ConstantTimeCompare([]byte(h), []byte(c.Value)) != 1 {
		return false
	}
	return s.sameOrigin(r)
}

// sameOrigin 校验 Origin 与本次请求的主机同站：只比主机名，忽略 scheme 与端口。
// 不能用全串后缀比对：反向代理（隧道、内网转发）常改写 Host 或补上端口，
// 那样会把自己的请求判成跨站，而 GET 不校验 CSRF 所以只表现为「登出等写操作莫名 403」。
// cookie 本身不按端口隔离，忽略端口不会放宽实际边界。
func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // 非浏览器客户端（curl、脚本）不带 Origin
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	host := r.Host
	if s.trustProxyEnabled() {
		if xh := r.Header.Get("X-Forwarded-Host"); xh != "" {
			if i := strings.IndexByte(xh, ','); i >= 0 {
				xh = xh[:i]
			}
			if v := strings.TrimSpace(xh); v != "" {
				host = v
			}
		}
	}
	return strings.EqualFold(hostOnly(u.Host), hostOnly(host))
}

// hostOnly 去掉主机名的端口部分（含 IPv6 的 [::1]:8080 写法）。
func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) (store.Session, error) {
	id := randomHex(32)
	exp := time.Now().Add(sessionTTL)
	sess := store.Session{ID: id, ExpiresAt: exp.Unix(), IP: s.clientIP(r), UserAgent: r.UserAgent(), CreatedAt: time.Now().Unix()}
	if err := s.st.CreateSession(r.Context(), sess); err != nil {
		return sess, err
	}
	s.setCookie(w, r, sessionCookie, id, exp, true)
	csrf := randomHex(32)
	s.setCookie(w, r, csrfCookie, csrf, time.Now().Add(sessionTTL), false)
	return sess, nil
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, exp time.Time, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", Expires: exp,
		HttpOnly: httpOnly, SameSite: http.SameSiteLaxMode, Secure: s.isHTTPS(r),
	})
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return s.trustFwd && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxyEnabled() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				ip := strings.TrimSpace(part)
				if ip != "" && net.ParseIP(ip) != nil && !isPrivate(ip) {
					return ip
				}
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// trustProxyEnabled 以 settings 为唯一事实源（热加载），构造参数只作快照未就绪时的兜底。
func (s *Server) trustProxyEnabled() bool {
	if s.eng != nil {
		if snap := s.eng.Snapshot(); snap != nil {
			return snap.Settings.TrustProxy
		}
	}
	return s.trustFwd
}

func isPrivate(raw string) bool {
	ip := net.ParseIP(raw)
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

// --- 响应 ---

func (s *Server) ok(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
}

func (s *Server) fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "application/json") {
		http.Error(w, "unsupported content type", http.StatusUnsupportedMediaType)
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return false
	}
	if len(body) == 0 {
		return true
	}
	return json.Unmarshal(body, dst) == nil
}

func (s *Server) audit(ctx context.Context, actor, action, objType, objID, before, after string, r *http.Request) {
	_ = s.st.InsertAudit(ctx, store.AuditEntry{
		Actor: actor, Action: action, ObjectType: objType, ObjectID: objID,
		BeforeJSON: before, AfterJSON: after, IP: s.clientIP(r), UserAgent: r.UserAgent(),
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// randomBase64 生成调用 Token 的随机部分（32 字节 → 43 字符 base64url）。
func randomBase64(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return randomHex(32)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func (s *Server) settings(ctx context.Context) (model.Settings, error) {
	raw, err := s.st.LoadSettingsRaw(ctx)
	if err != nil {
		return model.Settings{}, err
	}
	return model.ParseSettings(raw), nil
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

var timeNow = time.Now
