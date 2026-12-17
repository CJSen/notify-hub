package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/engine"
	"notifyhub/internal/store"
)

const (
	maxBodyBytes  = 32 << 10
	maxTargetsTTL = 5 * time.Second
)

// 入参校验错误码（FR-01）
const (
	codeBadJSON     = 1001
	codeNoTarget    = 1002
	codeNoContent   = 1003
	codeContentLong = 1004
	codeBadTarget   = 1005
	codeBadCT       = 1006
	codeBadLink     = 1007
	codeBadWait     = 1008
	codeNoAuth      = 3001
	codeBadToken    = 3002
)

type Server struct {
	eng        *engine.Engine
	st         *store.Store
	log        *slog.Logger
	trustProxy bool
	started    time.Time
	guard      *authGuard

	cacheMu   sync.Mutex
	cacheAt   time.Time
	cacheBody []byte

	touchMu sync.Mutex
	touchAt time.Time
}

func New(eng *engine.Engine, st *store.Store, log *slog.Logger, trustProxy bool) *Server {
	return &Server{eng: eng, st: st, log: log, trustProxy: trustProxy, started: time.Now(), guard: newAuthGuard()}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("POST /api/v1/notify", s.handleNotify)
	mux.HandleFunc("GET /api/v1/targets", s.handleTargets)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, engine.CodeTargetNotFound, "not found")
	})
	return s.recoverMW(s.accessLog(mux))
}

func (s *Server) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("HTTP handler panic", "panic", fmt.Sprint(rec), "path", r.URL.Path)
				writeErr(w, 500, engine.CodeInternal, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
			s.log.Debug("http", "method", r.Method, "path", r.URL.Path,
				"ip", s.clientIP(r), "dur_ms", time.Since(start).Milliseconds())
		}
	})
}

// --- handlers ---

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{
		"status":   "ok",
		"version":  Version,
		"uptime_s": int(time.Since(s.started).Seconds()),
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.st.Ping(r.Context()); err != nil {
		s.log.Error("readyz 失败", "err", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]any{"status": "db_unavailable"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
}

type notifyBody struct {
	Target      string `json:"target"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Link        string `json:"link"`
	ContentType string `json:"content_type"`
	Wait        string `json:"wait"`
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)

	// 1) Content-Type 与体积（BR-01-01/03）
	if !isJSON(r.Header.Get("Content-Type")) {
		s.log.Warn("请求被拒", "reason", "invalid_content_type", "ip", ip,
			"content_type", truncateRunes(r.Header.Get("Content-Type"), 64))
		writeErr(w, 400, codeBadJSON, "invalid json body")
		return
	}
	// 2) 鉴权（FR-02）
	if out, ok := s.authorize(w, r, ip); !ok {
		writeOut(w, out)
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		s.log.Warn("请求被拒", "reason", "read_body_failed", "ip", ip, "errcode", codeBadJSON)
		writeErr(w, 400, codeBadJSON, "invalid json body")
		return
	}
	var body notifyBody
	if err := json.Unmarshal(raw, &body); err != nil {
		s.log.Warn("请求被拒", "reason", "invalid_json", "ip", ip, "errcode", codeBadJSON)
		writeErr(w, 400, codeBadJSON, "invalid json body")
		return
	}

	req, out := validate(&body, s.clientIP(r), r.UserAgent(), r.Header.Get("X-Source"))
	if out != nil {
		s.log.Warn("请求参数校验失败", "errcode", out.ErrCode, "errmsg", out.ErrMsg,
			"target", truncateRunes(body.Target, 64), "ip", ip)
		writeOut(w, *out)
		return
	}

	// 4) 全局 QPS
	if !s.eng.AllowGlobal(r.Context()) {
		writeOut(w, engine.Outcome{Status: 429, ErrCode: engine.CodeRateLimited, ErrMsg: "rate limited", RetryAfter: 1})
		return
	}
	// 5..13) 引擎内完成
	res := s.eng.Notify(r.Context(), req)
	writeOut(w, res)
}

func (s *Server) handleTargets(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if out, ok := s.authorize(w, r, ip); !ok {
		writeOut(w, out)
		return
	}

	s.cacheMu.Lock()
	if time.Since(s.cacheAt) < maxTargetsTTL && s.cacheBody != nil {
		body := s.cacheBody
		s.cacheMu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(body)
		return
	}
	s.cacheMu.Unlock()

	views := s.eng.Snapshot().TargetViews()
	body, _ := json.Marshal(map[string]any{"targets": views})
	s.cacheMu.Lock()
	s.cacheAt, s.cacheBody = time.Now(), body
	s.cacheMu.Unlock()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(body)
}

// --- 鉴权 ---

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, ip string) (engine.Outcome, bool) {
	now := time.Now()
	if blocked, remain := s.guard.blocked(ip, now); blocked {
		sec := int(remain.Seconds())
		if sec < 1 {
			sec = 1
		}
		out := engine.Outcome{Status: 429, ErrCode: engine.CodeRateLimited, ErrMsg: "rate limited", RetryAfter: sec}
		s.log.Warn("IP 因鉴权失败过多被临时封禁", "ip", ip, "remain_s", sec)
		return out, false
	}

	header := r.Header.Get("Authorization")
	token, ok := parseBearer(header)
	if !ok {
		s.guard.fail(ip, now)
		s.log.Warn("鉴权失败", "reason", "missing_authorization", "ip", ip, "ua", r.UserAgent())
		return engine.Outcome{Status: 401, ErrCode: codeNoAuth, ErrMsg: "missing authorization"}, false
	}
	if !verifyToken(token, s.eng.Snapshot().Settings.CallTokenHash) {
		s.guard.fail(ip, now)
		s.log.Warn("鉴权失败", "ip", ip, "ua", r.UserAgent(), "token_prefix", tokenPrefix(token))
		return engine.Outcome{Status: 401, ErrCode: codeBadToken, ErrMsg: "invalid token"}, false
	}
	s.guard.reset(ip)
	s.touchTokenAsync(ip)
	return engine.Outcome{}, true
}

// touchTokenAsync 记录 Token 使用痕迹（BR-02-06），10s 内最多写一次，避免每请求一次写库。
func (s *Server) touchTokenAsync(ip string) {
	s.touchMu.Lock()
	if time.Since(s.touchAt) < 10*time.Second {
		s.touchMu.Unlock()
		return
	}
	s.touchAt = time.Now()
	s.touchMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := s.st.TouchTokenUsage(ctx, ip); err != nil {
			s.log.Warn("记录 Token 使用失败", "err", err)
		}
	}()
}

// --- 校验 ---

func validate(b *notifyBody, ip, ua, source string) (engine.Request, *engine.Outcome) {
	fail := func(status, code int, msg string) (engine.Request, *engine.Outcome) {
		return engine.Request{}, &engine.Outcome{Status: status, ErrCode: code, ErrMsg: msg}
	}
	b.Target = strings.TrimSpace(b.Target)
	switch {
	case b.Target == "":
		return fail(400, codeNoTarget, "target is required")
	case len([]rune(b.Target)) > 64 || !validTarget(b.Target):
		return fail(400, codeBadTarget, "invalid target")
	}
	if strings.TrimSpace(b.Content) == "" {
		return fail(400, codeNoContent, "content is required")
	}
	if len([]rune(b.Content)) > 4000 {
		return fail(400, codeContentLong, "content too long (max 4000)")
	}
	if len([]rune(b.Title)) > 120 {
		return fail(400, codeContentLong, "title too long (max 120)")
	}
	if b.Link != "" {
		if len([]rune(b.Link)) > 2048 || !(strings.HasPrefix(b.Link, "http://") || strings.HasPrefix(b.Link, "https://")) {
			return fail(400, codeBadLink, "invalid link")
		}
	}
	if b.ContentType != "" && b.ContentType != "text" {
		return fail(400, codeBadCT, "unsupported content_type")
	}
	switch b.Wait {
	case "", "low", "normal", "high":
	default:
		return fail(400, codeBadWait, "invalid wait")
	}

	// BR-01-12：CRLF 归一化
	content := strings.ReplaceAll(b.Content, "\r\n", "\n")

	return engine.Request{
		Target:      b.Target,
		Title:       b.Title,
		Content:     content,
		Link:        b.Link,
		ContentType: "text",
		Wait:        b.Wait,
		Source:      sanitizeSource(source),
		SourceIP:    ip,
		UserAgent:   ua,
	}, nil
}

func validTarget(name string) bool {
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_':
		case r >= 0x4E00 && r <= 0x9FFF: // 常用汉字
		default:
			return false
		}
	}
	return true
}

func sanitizeSource(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 32 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return ""
		}
	}
	return s
}

// --- 工具 ---

func writeOut(w http.ResponseWriter, out engine.Outcome) {
	if out.RequestID != "" {
		w.Header().Set("X-Request-Id", out.RequestID)
	}
	if out.FallbackUsed != "" {
		w.Header().Set("X-Fallback-Used", out.FallbackUsed)
	}
	if out.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(out.RetryAfter))
	}
	status := out.Status
	if status == 0 {
		status = 200
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"errcode": out.ErrCode, "errmsg": out.ErrMsg})
}

func writeErr(w http.ResponseWriter, status, code int, msg string) {
	writeOut(w, engine.Outcome{Status: status, ErrCode: code, ErrMsg: msg})
}

func isJSON(ct string) bool {
	if ct == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mt == "application/json"
}

func parseBearer(h string) (string, bool) {
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	t := strings.TrimSpace(h[len(prefix):])
	return t, t != ""
}

func tokenPrefix(t string) string {
	if len(t) > 6 {
		return t[:6] + "***"
	}
	return "***"
}

// truncateRunes 把用户可控的日志字段裁到固定长度，避免超长输入刷日志。
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// trustProxyEnabled 以 settings 为唯一事实源（热加载），构造参数只作快照未就绪时的兜底。
func (s *Server) trustProxyEnabled() bool {
	if snap := s.eng.Snapshot(); snap != nil {
		return snap.Settings.TrustProxy
	}
	return s.trustProxy
}

func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxyEnabled() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				ip := strings.TrimSpace(part)
				if ip != "" && !isPrivate(ip) {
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

func isPrivate(ip string) bool {
	p := net.ParseIP(ip)
	if p == nil {
		return true
	}
	return p.IsLoopback() || p.IsPrivate() || p.IsLinkLocalUnicast() || p.IsUnspecified()
}
