package admin

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/model"
	"notifyhub/internal/store"
)

// Token 在 settings 中的存储键：hash 用于校验，enc 用于二次查看明文。
const (
	keyCallTokenHash = "call_token_hash"
	keyCallTokenEnc  = "call_token_enc"
)

var editableSettings = map[string]bool{
	"retry_max": true, "channel_timeout_ms": true, "channel_budget_ms": true,
	"global_qps": true, "wait_low_ms": true, "wait_normal_ms": true, "wait_high_ms": true,
	"wait_default_level": true, "dedup_enabled": true, "dedup_window_s": true, "dedup_max": true,
	"log_level": true, "retention_days": true, "log_content": true, "trust_proxy": true,
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	raw, err := s.st.LoadSettingsRaw(r.Context())
	if err != nil {
		s.fail(w, 500, "读取设置失败")
		return
	}
	out := map[string]string{}
	for k, v := range raw {
		switch k {
		case "call_token_hash", "call_token_enc", "webui_password_hash", "setup_token_hash":
			continue
		}
		out[k] = v
	}
	chans, _ := s.st.ListChannels(r.Context())
	s.ok(w, map[string]any{
		"settings":  out,
		"timezone":  time.Local.String(),
		"version":   s.version,
		"channels":  len(chans),
		"enabled":   countEnabled(chans),
	})
}

func countEnabled(chans []model.Channel) int {
	n := 0
	for _, c := range chans {
		if c.Enabled {
			n++
		}
	}
	return n
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	old, err := s.st.LoadSettingsRaw(ctx)
	if err != nil {
		s.fail(w, 500, "读取设置失败")
		return
	}
	next := map[string]string{}
	for k, v := range old {
		next[k] = v
	}
	for k, v := range body {
		if !editableSettings[k] {
			continue
		}
		next[k] = toString(v)
	}
	if err := validateSettings(next, body); err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	kv := map[string]string{}
	for k := range body {
		if editableSettings[k] {
			kv[k] = next[k]
		}
	}
	if len(kv) == 0 {
		s.ok(w, map[string]any{"saved": false})
		return
	}
	if err := s.st.SaveSettings(ctx, kv); err != nil {
		s.fail(w, 500, "保存设置失败")
		return
	}
	s.audit(ctx, "webui", "settings.update", "setting", strings.Join(keys(kv), ","),
		string(mustJSON(pick(old, kv))), string(mustJSON(kv)), r)
	s.ok(w, map[string]any{"saved": true})
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func pick(src map[string]string, keys map[string]string) map[string]string {
	out := map[string]string{}
	for k := range keys {
		out[k] = src[k]
	}
	return out
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func validateSettings(s map[string]string, changed map[string]any) error {
	intIn := func(key string, min, max int) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(s[key]))
		if err != nil || n < min || n > max {
			return 0, fmt.Errorf("%s 需在 %d–%d 之间", key, min, max)
		}
		return n, nil
	}
	if _, ok := changed["retry_max"]; ok {
		if _, err := intIn("retry_max", 0, 5); err != nil {
			return err
		}
	}
	if _, ok := changed["channel_timeout_ms"]; ok {
		if _, err := intIn("channel_timeout_ms", 1000, 60000); err != nil {
			return err
		}
	}
	if _, ok := changed["channel_budget_ms"]; ok {
		if _, err := intIn("channel_budget_ms", 5000, 60000); err != nil {
			return err
		}
	}
	if _, ok := changed["global_qps"]; ok {
		if _, err := intIn("global_qps", 1, 1000); err != nil {
			return err
		}
	}
	low, err := intIn("wait_low_ms", 0, 5000)
	if err != nil {
		return err
	}
	normal, err := intIn("wait_normal_ms", 0, 15000)
	if err != nil {
		return err
	}
	high, err := intIn("wait_high_ms", 0, 15000)
	if err != nil {
		return err
	}
	budget, err := intIn("channel_budget_ms", 5000, 60000)
	if err != nil {
		return err
	}
	if !(low < normal && normal < high) {
		return fmt.Errorf("等待档位必须满足 low < normal < high（当前 %d / %d / %d）", low, normal, high)
	}
	if high > budget {
		return fmt.Errorf("high 档位（%dms）不能超过单通道预算（%dms）", high, budget)
	}
	if lv := strings.TrimSpace(s["wait_default_level"]); lv != "low" && lv != "normal" && lv != "high" {
		return fmt.Errorf("默认等待档位只能是 low / normal / high")
	}
	if _, ok := changed["dedup_window_s"]; ok {
		if _, err := intIn("dedup_window_s", 10, 3600); err != nil {
			return err
		}
	}
	if _, ok := changed["dedup_max"]; ok {
		if _, err := intIn("dedup_max", 1, 20); err != nil {
			return err
		}
	}
	switch strings.TrimSpace(s["log_level"]) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("日志级别只能是 debug / info / warn / error")
	}
	if _, ok := changed["retention_days"]; ok {
		if _, err := intIn("retention_days", 7, 365); err != nil {
			return err
		}
	}
	return nil
}

// --- Token ---

// encryptToken 用主密钥加密 Token 明文，支持 WebUI 二次查看（BR-12-05）。
func (s *Server) encryptToken(token string) (string, error) {
	blob, err := s.kr.Encrypt([]byte(token))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(blob), nil
}

func (s *Server) decryptToken(enc string) (string, error) {
	blob, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	plain, err := s.kr.Decrypt(blob)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// maskToken 保留首 7 位与末 4 位，中间打码。
func maskToken(token string) string {
	if len(token) < 16 {
		return "nh_" + strings.Repeat("•", 12)
	}
	return token[:7] + strings.Repeat("•", 24) + token[len(token)-4:]
}

func (s *Server) handleTokenGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	raw, err := s.st.LoadSettingsRaw(ctx)
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	recent, _ := s.st.TokenRecentCalls(ctx, 10)
	if recent == nil {
		recent = []store.TokenCall{}
	}
	atoi := func(k string) int64 {
		n, _ := strconv.ParseInt(strings.TrimSpace(raw[k]), 10, 64)
		return n
	}
	// 仅在密文可解时才给出真实打码值，避免暴露「有密文但解不开」的错误信息。
	masked := "nh_" + strings.Repeat("•", 12)
	revealable := false
	if enc := raw[keyCallTokenEnc]; enc != "" {
		if token, derr := s.decryptToken(enc); derr == nil {
			masked = maskToken(token)
			revealable = true
		} else {
			s.log.Warn("解出调用 Token 密文失败", "err", derr)
		}
	}
	s.ok(w, map[string]any{
		"set":             raw[keyCallTokenHash] != "",
		"masked":          masked,
		"revealable":      revealable,
		"created_at":      atoi("token_created_at"),
		"last_used_at":    atoi("token_last_used_at"),
		"last_used_ip":    raw["token_last_used_ip"],
		"call_count":      atoi("token_call_count"),
		"recent":          recent,
		"password_set_at": atoi("password_changed_at"),
	})
}

// handleTokenReveal 返回 Token 明文，仅登录会话可调用，并写审计（BR-12-06）。
// 兼容旧库：无密文时回退读取 initial_token.txt，摘要匹配则回填密文。
func (s *Server) handleTokenReveal(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	raw, err := s.st.LoadSettingsRaw(ctx)
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	hash := raw[keyCallTokenHash]
	if hash == "" {
		s.fail(w, 409, "尚未生成调用 Token")
		return
	}
	token := ""
	if enc := raw[keyCallTokenEnc]; enc != "" {
		if t, derr := s.decryptToken(enc); derr == nil {
			token = t
		} else {
			s.log.Warn("解出调用 Token 密文失败", "err", derr)
		}
	}
	if token == "" {
		if b, ferr := os.ReadFile(filepath.Join(s.dataDir, "initial_token.txt")); ferr == nil {
			t := strings.TrimSpace(string(b))
			if t != "" && subtle.ConstantTimeCompare([]byte(hashToken(t)), []byte(hash)) == 1 {
				token = t
				if enc, eerr := s.encryptToken(t); eerr == nil {
					if serr := s.st.SaveSettings(ctx, map[string]string{keyCallTokenEnc: enc}); serr != nil {
						s.log.Warn("回填 Token 密文失败", "err", serr)
					}
				}
			}
		}
	}
	if token == "" {
		s.fail(w, 409, "当前 Token 由旧版本写入且无可用明文，请重置 Token")
		return
	}
	s.audit(ctx, "webui", "token.reveal", "token", "", "", "reveal", r)
	s.ok(w, map[string]any{"token": token})
}

type resetTokenReq struct {
	Confirm string `json:"confirm"`
}

func (s *Server) handleTokenReset(w http.ResponseWriter, r *http.Request, _ store.Session) {
	var b resetTokenReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	if strings.TrimSpace(b.Confirm) != "RESET" {
		s.fail(w, 400, "请输入 RESET 确认词")
		return
	}
	token := "nh_" + randomBase64(32)
	enc, err := s.encryptToken(token)
	if err != nil {
		s.fail(w, 500, "加密 Token 失败（主密钥异常）")
		return
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	if err := s.st.SaveSettings(r.Context(), map[string]string{
		keyCallTokenHash:     hashToken(token),
		keyCallTokenEnc:      enc,
		"token_created_at":   now,
		"token_last_used_at": "0",
		"token_last_used_ip": "",
		"token_call_count":   "0",
	}); err != nil {
		s.fail(w, 500, "写入 Token 失败")
		return
	}
	path := filepath.Join(s.dataDir, "initial_token.txt")
	_ = os.WriteFile(path, []byte(token+"\n"), 0o600)
	s.audit(r.Context(), "webui", "token.reset", "token", "", "", "reset", r)
	s.ok(w, map[string]any{"token": token})
}

// --- 审计 ---

func (s *Server) handleAuditList(w http.ResponseWriter, r *http.Request, _ store.Session) {
	from, to := parseRange(r)
	list, err := s.st.ListAudit(r.Context(), r.URL.Query().Get("object_type"),
		r.URL.Query().Get("actor"), from, to, 300)
	if err != nil {
		s.fail(w, 500, "读取审计日志失败")
		return
	}
	if list == nil {
		list = []store.AuditRow{}
	}
	s.ok(w, map[string]any{"items": list})
}

// --- 概览 / 健康 ---

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	rangeKey := r.URL.Query().Get("range")
	from, to := parseRange(r)
	cur, err := s.st.OverviewStats(ctx, from, to)
	if err != nil {
		s.fail(w, 500, "统计失败")
		return
	}
	span := to - from
	prev, _ := s.st.OverviewStats(ctx, from-span, from)

	bucket := "day"
	if rangeKey == "" || rangeKey == "today" {
		bucket = "hour"
	}
	trend, _ := s.st.Trend(ctx, from, to, bucket)
	for i := range trend {
		trend[i].Label = formatBucket(trend[i].Label, bucket)
	}
	top, _ := s.st.TopFailingChannels(ctx, from, to, 3)

	chans, _ := s.st.ListChannels(ctx)
	rates, _ := s.st.ChannelRates(ctx, time.Now().AddDate(0, 0, -7).Unix())
	channelSummary := make([]map[string]any, 0, len(chans))
	for _, c := range chans {
		rate := rates[c.ID]
		channelSummary = append(channelSummary, map[string]any{
			"id": c.ID, "name": c.Name, "type": c.Type, "enabled": c.Enabled,
			"status": channelStatus(c), "last_ok_at": c.LastOKAt, "last_error": c.LastError,
			"probe_last_status": c.ProbeLastStatus, "probe_last_at": c.ProbeLastAt,
			"success_7d": rate.Success, "failed_7d": rate.Failed,
		})
	}

	st, _ := s.settings(ctx)
	fb := map[string]any{"channel_id": st.FallbackChannelID, "probe_last_at": st.ProbeLastAt,
		"probe_last_status": st.ProbeLastStatus, "probe_enabled": st.ProbeEnabled}
	if st.FallbackChannelID != "" {
		if c, err := s.st.GetChannel(ctx, st.FallbackChannelID); err == nil {
			fb["name"], fb["type"], fb["enabled"] = c.Name, c.Type, c.Enabled
		}
	}

	// 首页底部三张状态卡片需要 DB / QPS 信息，合并进同一响应，省一次往返。
	var dbSize int64
	if fi, err := os.Stat(filepath.Join(s.dataDir, "notify.db")); err == nil {
		dbSize = fi.Size()
	}

	s.ok(w, map[string]any{
		"current": cur, "previous": prev, "trend": trend, "top_failures": top,
		"channels": channelSummary, "fallback": fb, "from": from, "to": to,
		"db_ok": s.st.Ping(ctx) == nil, "db_size": dbSize,
		"qps": s.eng.RecentQPS(), "qps_limit": st.GlobalQPS,
		"timezone": time.Local.String(), "version": s.version,
	})
}

// channelStatus 把库里的 status 归一成界面三档：ok / error / inactive。
// 新通道默认 status='ok' 但从未成功过，界面应显示「未激活」而不是「正常」。
func channelStatus(c model.Channel) string {
	if c.Status == "error" {
		return "error"
	}
	if c.LastOKAt > 0 {
		return "ok"
	}
	return "inactive"
}

func formatBucket(label, bucket string) string {
	if bucket == "hour" {
		if t, err := time.ParseInLocation("2006-01-02 15", label, time.Local); err == nil {
			return t.Format("15:04")
		}
		return label
	}
	if t, err := time.ParseInLocation("2006-01-02", label, time.Local); err == nil {
		return t.Format("01-02")
	}
	return label
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	dbOK := s.st.Ping(ctx) == nil
	var size int64
	if st, err := os.Stat(filepath.Join(s.dataDir, "notify.db")); err == nil {
		size = st.Size()
	}
	chans, _ := s.st.ListChannels(ctx)
	st, _ := s.settings(ctx)
	s.ok(w, map[string]any{
		"db_ok": dbOK, "db_size": size, "uptime_s": int(time.Since(s.started).Seconds()),
		"version": s.version, "qps": s.eng.RecentQPS(), "qps_limit": st.GlobalQPS,
		"channels": len(chans), "enabled_channels": countEnabled(chans),
		"timezone": time.Local.String(),
	})
}
