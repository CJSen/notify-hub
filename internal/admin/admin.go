package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/engine"
	"notifyhub/internal/model"
	"notifyhub/internal/probe"
	"notifyhub/internal/qqbind"
	"notifyhub/internal/qqdisc"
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
)

// Server 提供 WebUI 的管理 API（/admin/api）。
type Server struct {
	st       *store.Store
	eng      *engine.Engine
	kr       *secret.Keyring
	log      *slog.Logger
	probe    *probe.Runner
	disc     *qqdisc.Manager
	bind     *qqbind.Manager
	dataDir  string
	version  string
	started  time.Time
	trustFwd bool

	loginMu sync.Mutex
	login   map[string]*loginEntry
}

type loginEntry struct {
	fails    int
	firstAt  time.Time
	lockTill time.Time
}

func New(st *store.Store, eng *engine.Engine, kr *secret.Keyring, log *slog.Logger, pr *probe.Runner,
	disc *qqdisc.Manager, bind *qqbind.Manager, dataDir, version string, trustForward bool) *Server {
	if disc == nil {
		disc = qqdisc.New()
	}
	if bind == nil {
		bind = qqbind.New(nil)
	}
	return &Server{
		st: st, eng: eng, kr: kr, log: log, probe: pr, disc: disc, bind: bind,
		dataDir: dataDir, version: version,
		started: time.Now(), trustFwd: trustForward, login: map[string]*loginEntry{},
	}
}

// Handler 返回挂载在 /admin/api 下的路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /admin/api/bootstrap", s.handleBootstrap)
	mux.HandleFunc("POST /admin/api/setup", s.handleSetup)
	mux.HandleFunc("POST /admin/api/login", s.handleLogin)

	mux.HandleFunc("POST /admin/api/logout", s.authed(s.handleLogout))
	mux.HandleFunc("GET /admin/api/me", s.authed(s.handleMe))
	mux.HandleFunc("POST /admin/api/password", s.authed(s.handleChangePassword))
	mux.HandleFunc("GET /admin/api/health", s.authed(s.handleHealth))
	mux.HandleFunc("GET /admin/api/overview", s.authed(s.handleOverview))

	mux.HandleFunc("GET /admin/api/channels", s.authed(s.handleChannelList))
	mux.HandleFunc("POST /admin/api/channels", s.authed(s.handleChannelCreate))
	mux.HandleFunc("GET /admin/api/channels/{id}", s.authed(s.handleChannelGet))
	mux.HandleFunc("PUT /admin/api/channels/{id}", s.authed(s.handleChannelUpdate))
	mux.HandleFunc("DELETE /admin/api/channels/{id}", s.authed(s.handleChannelDelete))
	mux.HandleFunc("POST /admin/api/channels/{id}/enabled", s.authed(s.handleChannelEnabled))
	mux.HandleFunc("POST /admin/api/channels/{id}/test", s.authed(s.handleChannelTest))
	mux.HandleFunc("GET /admin/api/names/check", s.authed(s.handleNameCheck))

	mux.HandleFunc("GET /admin/api/groups", s.authed(s.handleGroupList))
	mux.HandleFunc("POST /admin/api/groups", s.authed(s.handleGroupCreate))
	mux.HandleFunc("PUT /admin/api/groups/{id}", s.authed(s.handleGroupUpdate))
	mux.HandleFunc("DELETE /admin/api/groups/{id}", s.authed(s.handleGroupDelete))

	mux.HandleFunc("GET /admin/api/fallback", s.authed(s.handleFallbackGet))
	mux.HandleFunc("PUT /admin/api/fallback", s.authed(s.handleFallbackSave))
	mux.HandleFunc("POST /admin/api/fallback/probe", s.authed(s.handleProbeNow))
	mux.HandleFunc("GET /admin/api/fallback/probes", s.authed(s.handleProbeHistory))

	mux.HandleFunc("GET /admin/api/messages", s.authed(s.handleMessageList))
	mux.HandleFunc("GET /admin/api/messages/export.csv", s.authed(s.handleMessageExport))
	mux.HandleFunc("GET /admin/api/messages/{id}", s.authed(s.handleMessageGet))
	mux.HandleFunc("POST /admin/api/messages/{id}/retry", s.authed(s.handleMessageRetry))

	mux.HandleFunc("GET /admin/api/settings", s.authed(s.handleSettingsGet))
	mux.HandleFunc("PUT /admin/api/settings", s.authed(s.handleSettingsSave))
	mux.HandleFunc("GET /admin/api/token", s.authed(s.handleTokenGet))
	mux.HandleFunc("POST /admin/api/token/reveal", s.authed(s.handleTokenReveal))
	mux.HandleFunc("POST /admin/api/token/reset", s.authed(s.handleTokenReset))
	mux.HandleFunc("GET /admin/api/audit", s.authed(s.handleAuditList))

	// QQ 辅助能力：临时 WS 取 openid / 扫码创建机器人
	mux.HandleFunc("POST /admin/api/qq/discover/start", s.authed(s.handleQQDiscoverStart))
	mux.HandleFunc("GET /admin/api/qq/discover/{id}", s.authed(s.handleQQDiscoverGet))
	mux.HandleFunc("POST /admin/api/qq/discover/{id}/cancel", s.authed(s.handleQQDiscoverCancel))
	mux.HandleFunc("POST /admin/api/qq/qr/start", s.authed(s.handleQQQRStart))
	mux.HandleFunc("GET /admin/api/qq/qr/poll", s.authed(s.handleQQQRPoll))
	mux.HandleFunc("POST /admin/api/qq/qr/cancel", s.authed(s.handleQQQRCancel))

	mux.HandleFunc("/admin/api/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, http.StatusNotFound, "接口不存在")
	})
	return s.recoverMW(mux)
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
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.currentSession(w, r)
		if !ok {
			s.fail(w, http.StatusUnauthorized, "登录已失效，请重新登录")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.checkCSRF(r) {
				s.fail(w, http.StatusForbidden, "CSRF 校验失败，请刷新页面重试")
				return
			}
		}
		h(w, r, sess)
	}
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
	// 同源校验（有 Origin 时）
	if origin := r.Header.Get("Origin"); origin != "" {
		if !strings.HasSuffix(origin, "://"+r.Host) {
			return false
		}
	}
	return true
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
	if snap := s.eng.Snapshot(); snap != nil {
		return snap.Settings.TrustProxy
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
