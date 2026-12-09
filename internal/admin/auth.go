package admin

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"notifyhub/internal/store"
)

const (
	loginWindow = 5 * time.Minute
	loginMax    = 5
	lockFor     = 10 * time.Minute
)

// EnsureSetupToken 在未完成初始化时生成一次性 Setup Token（BR-10-02）。
// 返回明文，供启动时打印；已初始化则返回空串。
func (s *Server) EnsureSetupToken(ctx context.Context) (string, error) {
	raw, err := s.st.LoadSettingsRaw(ctx)
	if err != nil {
		return "", err
	}
	if raw["setup_done"] == "true" {
		return "", nil
	}
	token := "st_" + randomHex(11) // 3 + 22 = 25 字符，足够随机
	if err := s.st.SaveSettings(ctx, map[string]string{
		"setup_token_hash": hashToken(token),
	}); err != nil {
		return "", err
	}
	path := filepath.Join(s.dataDir, "setup_token.txt")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	raw, err := s.st.LoadSettingsRaw(r.Context())
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	s.ok(w, map[string]any{
		"setup_done": raw["setup_done"] == "true",
		"version":    s.version,
		"uptime_s":   int(time.Since(s.started).Seconds()),
		"timezone":   time.Local.String(),
	})
}

type setupBody struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var b setupBody
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	raw, err := s.st.LoadSettingsRaw(r.Context())
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	if raw["setup_done"] == "true" {
		s.fail(w, 409, "已完成初始化，请直接登录")
		return
	}
	stored := raw["setup_token_hash"]
	if stored == "" || subtle.ConstantTimeCompare([]byte(hashToken(strings.TrimSpace(b.Token))), []byte(stored)) != 1 {
		s.fail(w, 401, "Setup Token 不正确")
		return
	}
	if err := validatePassword(b.Password); err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(b.Password), 10)
	if err != nil {
		s.fail(w, 500, "生成密码摘要失败")
		return
	}
	if err := s.st.SaveSettings(r.Context(), map[string]string{
		"webui_password_hash": string(hash),
		"setup_done":          "true",
		"setup_token_hash":    "",
		"password_changed_at": strconv.FormatInt(timeNow().Unix(), 10),
	}); err != nil {
		s.fail(w, 500, "保存配置失败")
		return
	}
	_ = os.Remove(filepath.Join(s.dataDir, "setup_token.txt"))
	if _, err := s.newSession(w, r); err != nil {
		s.fail(w, 500, "创建会话失败")
		return
	}
	s.audit(r.Context(), "webui", "setup.done", "session", "", "", "", r)
	s.ok(w, map[string]any{"setup_done": true})
}

type loginBody struct {
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var b loginBody
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	ip := s.clientIP(r)
	if remain, locked := s.loginLocked(ip); locked {
		w.Header().Set("Retry-After", strconv.Itoa(int(remain.Seconds())+1))
		s.fail(w, 429, fmt.Sprintf("登录失败次数过多，请 %d 分钟后再试", int(remain.Minutes())+1))
		return
	}
	raw, err := s.st.LoadSettingsRaw(r.Context())
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	if raw["setup_done"] != "true" || raw["webui_password_hash"] == "" {
		s.fail(w, 409, "尚未完成初始化")
		return
	}
	if b.Password == "" || bcrypt.CompareHashAndPassword([]byte(raw["webui_password_hash"]), []byte(b.Password)) != nil {
		s.loginFail(ip)
		s.audit(r.Context(), "webui", "login.failed", "session", "", "", "", r)
		s.fail(w, 401, "密码不正确")
		return
	}
	s.loginReset(ip)
	if _, err := s.newSession(w, r); err != nil {
		s.fail(w, 500, "创建会话失败")
		return
	}
	s.audit(r.Context(), "webui", "login.success", "session", "", "", "", r)
	s.ok(w, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, sess store.Session) {
	_ = s.st.DeleteSession(r.Context(), sess.ID)
	s.clearSessionCookies(w)
	s.audit(r.Context(), "webui", "logout", "session", sess.ID, "", "", r)
	s.ok(w, map[string]any{"ok": true})
}

// clearSessionCookies 下发删除指令。
// 登录时 Secure 取决于当时是否 HTTPS，这里无法确定浏览器手里那份带不带 Secure，
// 因此带与不带 Secure 各发一次，保证两种情况都能删掉；
// 只发一种的话，属性不匹配的 cookie 会留在浏览器里，表现为「退出后刷新又进去了」。
func (s *Server) clearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{sessionCookie, csrfCookie} {
		for _, secure := range []bool{false, true} {
			http.SetCookie(w, &http.Cookie{
				Name: name, Value: "", Path: "/", MaxAge: -1,
				HttpOnly: name == sessionCookie,
				SameSite: http.SameSiteLaxMode, Secure: secure,
			})
		}
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, sess store.Session) {
	s.ok(w, map[string]any{
		"setup_done": true,
		"version":    s.version,
		"uptime_s":   int(time.Since(s.started).Seconds()),
		"timezone":   time.Local.String(),
		"session":    map[string]any{"ip": sess.IP, "created_at": sess.CreatedAt, "expires_at": sess.ExpiresAt},
	})
}

type passwordBody struct {
	Old string `json:"old"`
	New string `json:"new"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, _ store.Session) {
	var b passwordBody
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	raw, err := s.st.LoadSettingsRaw(r.Context())
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(raw["webui_password_hash"]), []byte(b.Old)) != nil {
		s.fail(w, 400, "当前密码不正确")
		return
	}
	if err := validatePassword(b.New); err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	if b.New == b.Old {
		s.fail(w, 400, "新密码不能与当前密码相同")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(b.New), 10)
	if err != nil {
		s.fail(w, 500, "生成密码摘要失败")
		return
	}
	if err := s.st.SaveSettings(r.Context(), map[string]string{
		"webui_password_hash": string(hash),
		"password_changed_at": strconv.FormatInt(timeNow().Unix(), 10),
	}); err != nil {
		s.fail(w, 500, "保存配置失败")
		return
	}
	_ = s.st.DeleteAllSessions(r.Context())
	s.clearSessionCookies(w)
	s.audit(r.Context(), "webui", "password.change", "setting", "webui_password_hash", "", "", r)
	s.ok(w, map[string]any{"relogin": true})
}

func validatePassword(p string) error {
	if len([]rune(p)) < 12 {
		return errors.New("密码至少 12 个字符")
	}
	var letter, digit bool
	for _, r := range p {
		if unicode.IsLetter(r) {
			letter = true
		}
		if unicode.IsDigit(r) {
			digit = true
		}
	}
	if !letter || !digit {
		return errors.New("密码必须同时包含字母与数字")
	}
	return nil
}

// --- 登录失败限流（BR-10-07） ---

func (s *Server) loginLocked(ip string) (time.Duration, bool) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	e := s.login[ip]
	if e == nil {
		return 0, false
	}
	now := time.Now()
	if e.lockTill.After(now) {
		return e.lockTill.Sub(now), true
	}
	if now.Sub(e.firstAt) > loginWindow {
		delete(s.login, ip)
	}
	return 0, false
}

func (s *Server) loginFail(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	e := s.login[ip]
	if e == nil || now.Sub(e.firstAt) > loginWindow {
		e = &loginEntry{firstAt: now}
		s.login[ip] = e
	}
	e.fails++
	if e.fails >= loginMax {
		e.lockTill = now.Add(lockFor)
		e.fails = 0
		e.firstAt = now
	}
}

func (s *Server) loginReset(ip string) {
	s.loginMu.Lock()
	delete(s.login, ip)
	s.loginMu.Unlock()
}
