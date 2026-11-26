package admin

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/probe"
	"notifyhub/internal/store"
)

func (s *Server) handleFallbackGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	st, err := s.settings(ctx)
	if err != nil {
		s.fail(w, 500, "读取配置失败")
		return
	}
	chans, _ := s.st.ListChannels(ctx)
	list := make([]map[string]any, 0, len(chans))
	for _, c := range chans {
		list = append(list, map[string]any{
			"id": c.ID, "name": c.Name, "type": c.Type, "enabled": c.Enabled, "status": channelStatus(c),
		})
	}
	resp := map[string]any{
		"channel_id":            st.FallbackChannelID,
		"probe_enabled":         st.ProbeEnabled,
		"probe_period":          st.ProbePeriod,
		"probe_time":            st.ProbeTime,
		"probe_weekday":         st.ProbeWeekday,
		"probe_monthday":        st.ProbeMonthday,
		"probe_content":         st.ProbeContent,
		"probe_last_at":         st.ProbeLastAt,
		"probe_last_status":     st.ProbeLastStatus,
		"timezone":              time.Local.String(),
		"channels":              list,
	}
	if st.FallbackChannelID != "" {
		if c, err := s.st.GetChannel(ctx, st.FallbackChannelID); err == nil {
			resp["channel_name"], resp["channel_type"] = c.Name, c.Type
			resp["channel_enabled"], resp["channel_status"] = c.Enabled, channelStatus(c)
		}
		lastOK, _ := s.st.LastProbeOK(ctx, st.FallbackChannelID)
		fails, _ := s.st.ConsecutiveProbeFailures(ctx, st.FallbackChannelID)
		resp["last_success_at"] = lastOK
		resp["consecutive_failures"] = fails
		if next, ok := probe.NextDue(st, time.Now()); ok {
			resp["next_at"] = next.Unix()
		}
	}
	probes, _ := s.st.ListProbes(ctx, 10)
	if probes == nil {
		probes = []store.ProbeRecord{}
	}
	resp["probes"] = probes
	s.ok(w, resp)
}

type fallbackReq struct {
	ChannelID     string `json:"channel_id"`
	ProbeEnabled  bool   `json:"probe_enabled"`
	ProbePeriod   string `json:"probe_period"`
	ProbeTime     string `json:"probe_time"`
	ProbeWeekday  int    `json:"probe_weekday"`
	ProbeMonthday int    `json:"probe_monthday"`
	ProbeContent  string `json:"probe_content"`
}

func (s *Server) handleFallbackSave(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	var b fallbackReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	b.ChannelID = strings.TrimSpace(b.ChannelID)
	if b.ChannelID != "" {
		if _, err := s.st.GetChannel(ctx, b.ChannelID); err != nil {
			s.fail(w, 400, "所选通道不存在")
			return
		}
	}
	if b.ProbeEnabled && b.ChannelID == "" {
		s.fail(w, 400, "请先选择兜底通道再开启自检")
		return
	}
	switch b.ProbePeriod {
	case "daily", "weekly", "monthly":
	default:
		s.fail(w, 400, "自检周期只能是每天 / 每周 / 每月")
		return
	}
	if _, _, ok := parseHM(b.ProbeTime); !ok {
		s.fail(w, 400, "自检时间格式应为 HH:mm")
		return
	}
	// 星期/日期只在对应周期下有意义，其余周期一律归零，避免无意义校验与脏数据。
	if b.ProbePeriod == "weekly" {
		if b.ProbeWeekday < 1 || b.ProbeWeekday > 7 {
			s.fail(w, 400, "星期需在 1–7 之间")
			return
		}
	} else {
		b.ProbeWeekday = 0
	}
	if b.ProbePeriod == "monthly" {
		if b.ProbeMonthday < 1 || b.ProbeMonthday > 28 {
			s.fail(w, 400, "日期需在 1–28 之间")
			return
		}
	} else {
		b.ProbeMonthday = 0
	}
	content := strings.TrimSpace(b.ProbeContent)
	if content == "" {
		content = probe.DefaultContent
	}
	if len([]rune(content)) > 500 {
		s.fail(w, 400, "自检内容需 ≤ 500 字符")
		return
	}
	old, _ := s.settings(ctx)
	kv := map[string]string{
		"fallback_channel_id": b.ChannelID,
		"probe_enabled":       strconv.FormatBool(b.ProbeEnabled),
		"probe_period":        b.ProbePeriod,
		"probe_time":          b.ProbeTime,
		"probe_weekday":       strconv.Itoa(b.ProbeWeekday),
		"probe_monthday":      strconv.Itoa(b.ProbeMonthday),
		"probe_content":       content,
	}
	// 更换兜底通道或首次配置时，把游标推进到现在，避免立刻补一次历史自检。
	if b.ChannelID != old.FallbackChannelID || old.ProbeLastAt == 0 {
		kv["probe_last_at"] = strconv.FormatInt(time.Now().Unix(), 10)
		kv["probe_last_status"] = ""
	}
	if err := s.st.SaveSettings(ctx, kv); err != nil {
		s.fail(w, 500, "保存失败")
		return
	}
	s.audit(ctx, "webui", "fallback.update", "setting", "fallback_channel_id",
		old.FallbackChannelID, b.ChannelID, r)
	s.ok(w, map[string]any{"saved": true})
}

func (s *Server) handleProbeNow(w http.ResponseWriter, r *http.Request, _ store.Session) {
	rec, err := s.probe.RunOnce(r.Context(), "manual")
	if err != nil {
		s.fail(w, 500, "自检执行失败："+err.Error())
		return
	}
	s.audit(r.Context(), "webui", "probe.run", "setting", "probe", "", rec.Status, r)
	s.ok(w, rec)
}

func (s *Server) handleProbeHistory(w http.ResponseWriter, r *http.Request, _ store.Session) {
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	list, err := s.st.ListProbes(r.Context(), limit)
	if err != nil {
		s.fail(w, 500, "读取自检记录失败")
		return
	}
	if list == nil {
		list = []store.ProbeRecord{}
	}
	s.ok(w, map[string]any{"probes": list})
}

// probeStatusLabel 供前端展示。
func probeStatusLabel(st string) string {
	switch st {
	case "ok":
		return "成功"
	case "failed":
		return "失败"
	case "missed":
		return "错过"
	case "skipped":
		return "跳过"
	}
	return st
}

func parseHM(v string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}
