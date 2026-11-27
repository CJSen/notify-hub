// Package probe 实现兜底通道的定时自检（FR-21）。
// 调度完全在进程内完成：每 30 秒检查一次是否到期，错过不补发。
package probe

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/engine"
	"notifyhub/internal/model"
	"notifyhub/internal/store"
)

const (
	missGrace = 10 * time.Minute // 超过这个窗口视为停机错过，只记 missed
	// 自检内容默认值（PRD FR-21）
	DefaultContent = "[notify-hub 自检] 该消息用于验证兜底通道连通性，请忽略。"
)

type Runner struct {
	eng *engine.Engine
	st  *store.Store
	log *slog.Logger
	mu  sync.Mutex // 串行化自检，避免手动与定时撞车
}

func New(eng *engine.Engine, st *store.Store, log *slog.Logger) *Runner {
	return &Runner{eng: eng, st: st, log: log}
}

func (r *Runner) Start(ctx context.Context) {
	r.log.Info("兜底自检调度已启动", "tick", "30s")
	t := time.NewTicker(30 * time.Second)
	go func() {
		defer t.Stop()
		r.Tick(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				r.Tick(ctx)
			}
		}
	}()
}

// Tick 检查一次是否到期；到期则执行，超过 grace 记 missed。
func (r *Runner) Tick(ctx context.Context) {
	s, err := r.settings(ctx)
	if err != nil {
		r.log.Warn("读取自检配置失败", "err", err)
		return
	}
	if !s.ProbeEnabled || s.FallbackChannelID == "" {
		return
	}
	now := time.Now()
	occ, ok := lastOccurrence(s, now)
	if !ok {
		return
	}
	last := time.Unix(s.ProbeLastAt, 0)
	if !occ.After(last) {
		return
	}
	if now.Sub(occ) > missGrace {
		// 停机错过：记录一条 missed 并推进游标，等待下一个周期。
		rec := store.ProbeRecord{
			ChannelID: s.FallbackChannelID, ChannelName: r.channelName(ctx, s.FallbackChannelID),
			Trigger: "schedule", Status: "missed", ErrorMsg: "进程停机，未补发", CreatedAt: now.Unix(),
		}
		r.insert(ctx, &rec)
		_ = r.st.SaveSettings(ctx, map[string]string{
			"probe_last_at":     strconv.FormatInt(now.Unix(), 10),
			"probe_last_status": "missed",
		})
		r.log.Warn("兜底自检错过执行", "at", occ.Format(time.RFC3339), "channel_id", s.FallbackChannelID)
		return
	}
	r.log.Info("兜底自检到期，开始执行", "trigger", "schedule",
		"due_at", occ.Format(time.RFC3339), "channel_id", s.FallbackChannelID)
	if _, err := r.RunOnce(ctx, "schedule"); err != nil {
		r.log.Warn("兜底自检失败", "trigger", "schedule", "err", err)
	}
}

// RunOnce 立即执行一次自检，供手动按钮与调度器共用。
func (r *Runner) RunOnce(ctx context.Context, trigger string) (store.ProbeRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec := store.ProbeRecord{Trigger: trigger, CreatedAt: time.Now().Unix(), Status: "skipped"}
	r.log.Info("兜底自检开始", "trigger", trigger)
	s, err := r.settings(ctx)
	if err != nil {
		r.log.Error("兜底自检读取配置失败", "trigger", trigger, "err", err)
		return rec, err
	}
	chID := s.FallbackChannelID
	if chID == "" {
		rec.ErrorCode = "fallback_unavailable"
		rec.ErrorMsg = "未设置兜底通道"
		r.insert(ctx, &rec)
		r.log.Warn("兜底自检跳过", "trigger", trigger, "reason", rec.ErrorMsg)
		return rec, nil
	}
	snap := r.eng.Snapshot()
	ch := snap.Channels[chID]
	rec.ChannelID = chID
	if ch == nil {
		rec.ErrorCode = "fallback_unavailable"
		rec.ErrorMsg = "兜底通道已不存在"
		r.insert(ctx, &rec)
		r.saveLast(ctx, "skipped")
		r.log.Warn("兜底自检跳过", "trigger", trigger, "channel_id", chID, "reason", rec.ErrorMsg)
		return rec, nil
	}
	rec.ChannelName = ch.Name
	if !ch.Enabled {
		rec.ErrorCode = "fallback_unavailable"
		rec.ErrorMsg = "兜底通道已禁用"
		r.insert(ctx, &rec)
		_ = r.st.SetChannelProbe(ctx, chID, "skipped", time.Now().Unix())
		r.saveLast(ctx, "skipped")
		r.log.Warn("兜底自检跳过", "trigger", trigger, "channel", ch.Name, "reason", rec.ErrorMsg)
		return rec, nil
	}

	content := strings.TrimSpace(s.ProbeContent)
	if content == "" {
		content = DefaultContent
	}
	if runes := []rune(content); len(runes) > 500 {
		content = string(runes[:500])
	}

	start := time.Now()
	out := r.eng.Notify(ctx, engine.Request{
		Target:       ch.Name,
		Content:      content,
		Kind:         model.KindProbe,
		Wait:         "low",
		Source:       "system",
		SourceIP:     "127.0.0.1",
		UserAgent:    "notify-hub-probe",
		BypassBucket: true,
	})
	rec.LatencyMS = time.Since(start).Milliseconds()
	rec.MessageID = out.RequestID

	if out.Status == 200 {
		rec.Status = "ok"
	} else {
		rec.Status = "failed"
		rec.ErrorCode = "probe_failed"
		rec.ErrorMsg = out.ErrMsg
		if out.RequestID != "" {
			if m, err := r.st.GetMessage(ctx, out.RequestID); err == nil && m.DurationMS > 0 {
				rec.LatencyMS = m.DurationMS
			}
			if ds, err := r.st.RecentDeliveries(ctx, out.RequestID); err == nil {
				for i := len(ds) - 1; i >= 0; i-- {
					if ds[i].Status == model.DeliveryFailed {
						rec.ErrorCode = ds[i].ErrorCode
						rec.ErrorMsg = ds[i].ErrorMsg
						break
					}
				}
			}
		}
	}
	r.insert(ctx, &rec)
	_ = r.st.SetChannelProbe(ctx, chID, rec.Status, rec.CreatedAt)
	r.saveLast(ctx, rec.Status)
	if rec.Status == "ok" {
		r.log.Info("兜底自检完成", "trigger", trigger, "status", rec.Status,
			"channel", ch.Name, "latency_ms", rec.LatencyMS, "message_id", rec.MessageID)
	} else {
		r.log.Warn("兜底自检未通过", "trigger", trigger, "status", rec.Status,
			"channel", ch.Name, "latency_ms", rec.LatencyMS, "error_code", rec.ErrorCode,
			"error_msg", rec.ErrorMsg, "message_id", rec.MessageID)
	}
	return rec, nil
}

// insert 写入自检记录；失败必须留下错误日志，避免记录静默丢失。
func (r *Runner) insert(ctx context.Context, rec *store.ProbeRecord) {
	if err := r.st.InsertProbe(ctx, rec); err != nil {
		r.log.Error("写入自检记录失败", "trigger", rec.Trigger, "status", rec.Status,
			"channel_id", rec.ChannelID, "err", err)
	}
}

func (r *Runner) settings(ctx context.Context) (model.Settings, error) {
	raw, err := r.st.LoadSettingsRaw(ctx)
	if err != nil {
		return model.Settings{}, err
	}
	return model.ParseSettings(raw), nil
}

func (r *Runner) saveLast(ctx context.Context, status string) error {
	err := r.st.SaveSettings(ctx, map[string]string{
		"probe_last_at":     strconv.FormatInt(time.Now().Unix(), 10),
		"probe_last_status": status,
	})
	if err != nil {
		r.log.Error("更新自检游标失败", "status", status, "err", err)
	}
	return err
}

func (r *Runner) channelName(ctx context.Context, id string) string {
	c, err := r.st.GetChannel(ctx, id)
	if err != nil {
		return ""
	}
	return c.Name
}

// lastOccurrence 返回不晚于 now 的最近一个计划时间点。
func lastOccurrence(s model.Settings, now time.Time) (time.Time, bool) {
	hour, minute, ok := parseHM(s.ProbeTime)
	if !ok {
		return time.Time{}, false
	}
	at := func(day time.Time) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location())
	}
	period := strings.TrimSpace(s.ProbePeriod)
	switch period {
	case "daily", "":
		t := at(now)
		if t.After(now) {
			t = t.AddDate(0, 0, -1)
		}
		return t, true
	case "weekly":
		want := s.ProbeWeekday
		if want < 1 || want > 7 {
			want = 1
		}
		for i := 0; i <= 7; i++ {
			day := now.AddDate(0, 0, -i)
			if weekdayNum(day) != want {
				continue
			}
			t := at(day)
			if !t.After(now) {
				return t, true
			}
		}
	case "monthly":
		want := s.ProbeMonthday
		if want < 1 || want > 28 {
			want = 1
		}
		for i := 0; i <= 31; i++ {
			day := now.AddDate(0, 0, -i)
			if day.Day() != want {
				continue
			}
			t := at(day)
			if !t.After(now) {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// NextDue 供页面展示「下次自检」。
func NextDue(s model.Settings, now time.Time) (time.Time, bool) {
	hour, minute, ok := parseHM(s.ProbeTime)
	if !ok {
		return time.Time{}, false
	}
	period := strings.TrimSpace(s.ProbePeriod)
	for i := 0; i <= 366; i++ {
		day := now.AddDate(0, 0, i)
		switch period {
		case "weekly":
			want := s.ProbeWeekday
			if want < 1 || want > 7 {
				want = 1
			}
			if weekdayNum(day) != want {
				continue
			}
		case "monthly":
			want := s.ProbeMonthday
			if want < 1 || want > 28 {
				want = 1
			}
			if day.Day() != want {
				continue
			}
		}
		t := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location())
		if t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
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

func weekdayNum(t time.Time) int {
	w := int(t.Weekday())
	if w == 0 {
		return 7
	}
	return w
}
