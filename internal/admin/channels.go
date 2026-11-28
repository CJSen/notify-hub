package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/mask"
	"notifyhub/internal/model"
	"notifyhub/internal/provider/contract"
	"notifyhub/internal/store"
)

// secretKeys 判定统一走 internal/mask（含插件通过 SecretFields 声明的键），
// 不再在这里维护第二份白名单。
func (s *Server) secretFieldList(channelType string) []string {
	p, ok := s.providers.Sender(channelType)
	if !ok {
		return nil
	}
	sf, ok := p.(contract.SecretFieldsProvider)
	if !ok {
		return nil
	}
	return sf.SecretFields()
}

func (s *Server) secretSet(channelType string) map[string]bool {
	out := map[string]bool{}
	for _, k := range s.secretFieldList(channelType) {
		if k = strings.TrimSpace(k); k != "" {
			out[k] = true
		}
	}
	return out
}

func isSecret(extra map[string]bool, key string) bool {
	return mask.Secret(key) || extra[key]
}

type channelView struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Type            string            `json:"type"`
	Enabled         bool              `json:"enabled"`
	Status          string            `json:"status"`
	State           string            `json:"state"`
	TimeoutMS       int               `json:"timeout_ms"`
	LastOKAt        int64             `json:"last_ok_at"`
	LastError       string            `json:"last_error"`
	LastErrorAt     int64             `json:"last_error_at"`
	ProbeLastAt     int64             `json:"probe_last_at"`
	ProbeLastStatus string            `json:"probe_last_status"`
	CreatedAt       int64             `json:"created_at"`
	Groups          []store.GroupRef  `json:"groups"`
	IsFallback      bool              `json:"is_fallback"`
	Config          map[string]string `json:"config"`
	HasSecret       map[string]bool   `json:"has_secret"`
	RatePerMin      float64           `json:"rate_per_min"`
	RateLimit       float64           `json:"rate_limit"`
	MaxChars        int               `json:"max_chars"`
	Success7d       int               `json:"success_7d"`
	Failed7d        int               `json:"failed_7d"`
}

func (s *Server) decryptConfig(c model.Channel) (map[string]string, error) {
	cfg := map[string]string{}
	if len(c.ConfigEnc) == 0 {
		return cfg, nil
	}
	plain, err := s.kr.Decrypt(c.ConfigEnc)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (s *Server) channelView(ctx context.Context, c model.Channel, groups map[string][]store.GroupRef,
	rates map[string]store.ChannelRate, fallbackID string) channelView {
	cfg, err := s.decryptConfig(c)
	if err != nil {
		s.log.Warn("通道配置解密失败", "channel", c.Name, "err", err)
		cfg = map[string]string{}
	}
	v := channelView{
		ID: c.ID, Name: c.Name, Type: c.Type, Enabled: c.Enabled, Status: channelStatus(c), State: c.State,
		TimeoutMS: c.TimeoutMS, LastOKAt: c.LastOKAt, LastError: c.LastError, LastErrorAt: c.LastErrorAt,
		ProbeLastAt: c.ProbeLastAt, ProbeLastStatus: c.ProbeLastStatus, CreatedAt: c.CreatedAt,
		Groups: groups[c.ID], IsFallback: c.ID == fallbackID,
		Config: map[string]string{}, HasSecret: map[string]bool{},
	}
	if v.Groups == nil {
		v.Groups = []store.GroupRef{}
	}
	if r, ok := rates[c.ID]; ok {
		v.Success7d, v.Failed7d = r.Success, r.Failed
	}
	if sender, ok := s.eng.Registry().Get(c.Type); ok {
		v.MaxChars = sender.MaxChars()
		v.RateLimit = sender.Rate().PerMinute
	}
	if rp, err := strconv.ParseFloat(strings.TrimSpace(cfg["rate_per_min"]), 64); err == nil && rp > 0 {
		v.RatePerMin = rp
	} else {
		v.RatePerMin = v.RateLimit
	}
	secretSet := s.secretSet(c.Type)
	for k, val := range cfg {
		if isSecret(secretSet, k) {
			v.HasSecret[k] = val != ""
			v.Config[k] = ""
			continue
		}
		v.Config[k] = val
	}
	return v
}

func (s *Server) handleChannelList(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	chans, err := s.st.ListChannels(ctx)
	if err != nil {
		s.fail(w, 500, "读取通道失败")
		return
	}
	groups, _ := s.st.ChannelGroups(ctx)
	rates, _ := s.st.ChannelRates(ctx, time.Now().AddDate(0, 0, -7).Unix())
	st, _ := s.settings(ctx)
	out := make([]channelView, 0, len(chans))
	for _, c := range chans {
		out = append(out, s.channelView(ctx, c, groups, rates, st.FallbackChannelID))
	}
	s.ok(w, map[string]any{"channels": out})
}

type channelReq struct {
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Enabled    *bool             `json:"enabled"`
	TimeoutMS  int               `json:"timeout_ms"`
	RatePerMin float64           `json:"rate_per_min"`
	Config     map[string]string `json:"config"`
	Groups     []string          `json:"groups"`
}

func validName(name string) bool {
	n := []rune(strings.TrimSpace(name))
	if len(n) == 0 || len(n) > 64 {
		return false
	}
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_':
		case r >= 0x4E00 && r <= 0x9FFF:
		default:
			return false
		}
	}
	return true
}

func (s *Server) handleChannelCreate(w http.ResponseWriter, r *http.Request, _ store.Session) {
	var b channelReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	if !validName(b.Name) {
		s.fail(w, 400, "通道名为 1–64 字符，仅允许字母、数字、汉字、- 和 _")
		return
	}
	sender, ok := s.eng.Registry().Get(b.Type)
	if !ok {
		s.fail(w, 400, "不支持的通道类型："+b.Type)
		return
	}
	cfg := normalizeConfig(b.Config)
	s.applyConfigDefaults(b.Type, cfg)
	applyRate(cfg, b.RatePerMin, sender.Rate().PerMinute)
	if err := sender.Validate(cfg); err != nil {
		s.fail(w, 400, "参数校验失败："+err.Error())
		return
	}
	if b.TimeoutMS != 0 && (b.TimeoutMS < 1000 || b.TimeoutMS > 60000) {
		s.fail(w, 400, "单次超时需在 1–60 秒之间")
		return
	}
	enabled := true
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	enc, err := s.kr.Encrypt(mustJSON(cfg))
	if err != nil {
		s.fail(w, 500, "加密通道配置失败")
		return
	}
	id, err := s.st.CreateChannel(r.Context(), store.ChannelInput{
		Name: b.Name, Type: b.Type, ConfigEnc: enc, Enabled: enabled,
		TimeoutMS: b.TimeoutMS, GroupIDs: b.Groups,
	})
	if errors.Is(err, store.ErrNameTaken) {
		s.nameTaken(w, r, b.Name)
		return
	}
	if err != nil {
		s.fail(w, 500, "创建通道失败")
		return
	}
	_ = s.eng.Reload(r.Context())
	s.audit(r.Context(), "webui", "channel.create", "channel", id, "",
		string(mustJSON(store.MaskConfigWith(cfg, s.secretFieldList(b.Type)))), r)
	s.ok(w, map[string]any{"id": id})
}

func (s *Server) handleChannelGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	c, err := s.st.GetChannel(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "通道不存在")
		return
	}
	groups, _ := s.st.ChannelGroups(ctx)
	rates, _ := s.st.ChannelRates(ctx, time.Now().AddDate(0, 0, -7).Unix())
	st, _ := s.settings(ctx)
	s.ok(w, s.channelView(ctx, c, groups, rates, st.FallbackChannelID))
}

func (s *Server) handleChannelUpdate(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	old, err := s.st.GetChannel(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "通道不存在")
		return
	}
	var b channelReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	if !validName(b.Name) {
		s.fail(w, 400, "通道名为 1–64 字符，仅允许字母、数字、汉字、- 和 _")
		return
	}
	if b.Type == "" {
		b.Type = old.Type
	}
	if b.Type != old.Type {
		s.fail(w, 400, "通道类型不可修改，请新建通道")
		return
	}
	sender, ok := s.eng.Registry().Get(b.Type)
	if !ok {
		s.fail(w, 400, "不支持的通道类型："+b.Type)
		return
	}
	oldCfg, err := s.decryptConfig(old)
	if err != nil {
		s.fail(w, 500, "读取通道配置失败")
		return
	}
	secretFields := s.secretFieldList(b.Type)
	merged := mergeConfig(oldCfg, b.Config, s.secretSet(b.Type))
	s.applyConfigDefaults(b.Type, merged)
	applyRate(merged, b.RatePerMin, sender.Rate().PerMinute)
	if err := sender.Validate(merged); err != nil {
		s.fail(w, 400, "参数校验失败："+err.Error())
		return
	}
	if b.TimeoutMS != 0 && (b.TimeoutMS < 1000 || b.TimeoutMS > 60000) {
		s.fail(w, 400, "单次超时需在 1–60 秒之间")
		return
	}
	enc, err := s.kr.Encrypt(mustJSON(merged))
	if err != nil {
		s.fail(w, 500, "加密通道配置失败")
		return
	}
	enabled := old.Enabled
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	err = s.st.UpdateChannel(ctx, old.ID, store.ChannelInput{
		Name: b.Name, Type: b.Type, ConfigEnc: enc, Enabled: enabled,
		TimeoutMS: b.TimeoutMS, GroupIDs: b.Groups,
	})
	if errors.Is(err, store.ErrNameTaken) {
		s.nameTaken(w, r, b.Name)
		return
	}
	if err != nil {
		s.fail(w, 500, "保存通道失败")
		return
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "channel.update", "channel", old.ID,
		string(mustJSON(store.MaskConfigWith(oldCfg, secretFields))),
		string(mustJSON(store.MaskConfigWith(merged, secretFields))), r)
	s.ok(w, map[string]any{"id": old.ID})
}

func (s *Server) handleChannelDelete(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	c, err := s.st.GetChannel(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "通道不存在")
		return
	}
	refs, _ := s.st.CountChannelGroups(ctx, c.ID)
	if err := s.st.DeleteChannel(ctx, c.ID); err != nil {
		s.fail(w, 500, "删除通道失败")
		return
	}
	// 若删的是兜底通道，一并清空设置（BR-06-06）
	st, _ := s.settings(ctx)
	if st.FallbackChannelID == c.ID {
		_ = s.st.SaveSettings(ctx, map[string]string{"fallback_channel_id": ""})
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "channel.delete", "channel", c.ID, c.Name, "", r)
	s.ok(w, map[string]any{"groups": refs})
}

type enabledBody struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) handleChannelEnabled(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	var b enabledBody
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	id := r.PathValue("id")
	c, err := s.st.GetChannel(ctx, id)
	if err != nil {
		s.fail(w, 404, "通道不存在")
		return
	}
	if err := s.st.SetChannelEnabled(ctx, id, b.Enabled); err != nil {
		s.fail(w, 500, "更新通道状态失败")
		return
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "channel.toggle", "channel", id,
		fmt.Sprintf("enabled=%v", c.Enabled), fmt.Sprintf("enabled=%v", b.Enabled), r)
	s.ok(w, map[string]any{"enabled": b.Enabled})
}

func (s *Server) handleChannelTest(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	c, err := s.st.GetChannel(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "通道不存在")
		return
	}
	// 测试消息必须自报通道名：同一个人可能在多个群里都挂了机器人，只靠内容认不出是哪条通道发来的。
	content := fmt.Sprintf("notify-hub 测试消息 · 通道「%s」 · %s", c.Name, time.Now().Format("2006-01-02 15:04:05"))
	out := s.eng.Notify(ctx, engineRequest(c.Name, content, model.KindManualRetry, s.clientIP(r), r.UserAgent()))
	if out.RequestID != "" {
		_ = s.eng.Reload(ctx)
	}
	s.ok(w, map[string]any{
		"status": out.Status, "errcode": out.ErrCode, "errmsg": out.ErrMsg,
		"request_id": out.RequestID,
	})
}

func (s *Server) handleNameCheck(w http.ResponseWriter, r *http.Request, _ store.Session) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if !validName(name) {
		s.ok(w, map[string]any{"valid": false, "available": false, "message": "名称格式不合法"})
		return
	}
	kind, refID, err := s.st.NameOwner(r.Context(), name)
	if errors.Is(err, store.ErrNotFound) {
		s.ok(w, map[string]any{"valid": true, "available": true})
		return
	}
	owner := ""
	switch kind {
	case "channel":
		if c, err := s.st.GetChannel(r.Context(), refID); err == nil {
			owner = c.Name
		}
	case "group":
		if g, err := s.st.GetGroup(r.Context(), refID); err == nil {
			owner = g.Name
		}
	}
	s.ok(w, map[string]any{
		"valid": true, "available": false, "owner_kind": kind, "owner_name": owner,
		"message": fmt.Sprintf("名称已被%s %s 占用", map[string]string{"channel": "通道", "group": "分组"}[kind], owner),
	})
}

func (s *Server) nameTaken(w http.ResponseWriter, r *http.Request, name string) {
	kind, refID, _ := s.st.NameOwner(r.Context(), name)
	owner := ""
	switch kind {
	case "channel":
		if c, err := s.st.GetChannel(r.Context(), refID); err == nil {
			owner = c.Name
		}
	case "group":
		if g, err := s.st.GetGroup(r.Context(), refID); err == nil {
			owner = g.Name
		}
	}
	label := map[string]string{"channel": "通道", "group": "分组"}[kind]
	s.fail(w, 409, fmt.Sprintf("名称已被%s %s 占用", label, owner))
}

// applyConfigDefaults 由 Provider 自己声明配置默认值（contract.ConfigDefaulter），
// 公共通道逻辑不再为任何具体平台写死字段。
func (s *Server) applyConfigDefaults(channelType string, cfg map[string]string) {
	p, ok := s.providers.Sender(channelType)
	if !ok {
		return
	}
	d, ok := p.(contract.ConfigDefaulter)
	if !ok {
		return
	}
	for k, v := range d.DefaultConfig() {
		if strings.TrimSpace(cfg[k]) == "" {
			cfg[k] = v
		}
	}
}

func normalizeConfig(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

// mergeConfig 密钥留空表示不修改（BR-11-03）。
// extra 是插件声明的自定义密钥键，不能只认内置命名规则。
func mergeConfig(old, in map[string]string, extra map[string]bool) map[string]string {
	out := map[string]string{}
	for k, v := range old {
		out[k] = v
	}
	for k, v := range normalizeConfig(in) {
		if isSecret(extra, k) && v == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func applyRate(cfg map[string]string, want, limit float64) {
	if want > 0 && (limit == 0 || want < limit) {
		cfg["rate_per_min"] = strconv.FormatFloat(want, 'f', -1, 64)
		return
	}
	delete(cfg, "rate_per_min")
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
