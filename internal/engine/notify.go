package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/dedup"
	"notifyhub/internal/model"
	"notifyhub/internal/store"
)

// 业务错误码（FR-01 错误码表）
const (
	CodeOK             = 0
	CodePartialFailed  = 2001
	CodeTargetNotFound = 4001
	CodeNoEnabled      = 4003
	CodeRateLimited    = 5001
	CodeDuplicate      = 5002
	CodeInternal       = 6001
	CodeAllFailed      = 6002
)

type Request struct {
	Target      string
	Title       string
	Content     string
	Link        string
	ContentType string
	Wait        string
	Kind        string // 默认 notify
	RetryOf     string
	Source      string
	SourceIP    string
	UserAgent   string

	// OnlyChannelIDs 非空时仅向这些通道投递（手动重发「仅失败通道」，FR-22）。
	OnlyChannelIDs []string
	// BypassBucket 跳过通道令牌桶（兜底自检，BR-21-09）。
	BypassBucket bool
}

type Outcome struct {
	Status       int
	ErrCode      int
	ErrMsg       string
	RequestID    string
	FallbackUsed string
	RetryAfter   int
}

// Notify 执行一次完整投递（9.1 主流程）。
func (e *Engine) Notify(ctx context.Context, req Request) Outcome {
	start := time.Now()
	snap := e.Snapshot()
	s := snap.Settings

	kind := req.Kind
	if kind == "" {
		kind = model.KindNotify
	}
	waitLevel := req.Wait
	if waitLevel == "" {
		waitLevel = s.WaitDefaultLevel
	}
	applied := s.WaitFor(waitLevel)

	// 5) 重复内容抑制：仅 kind=notify 参与（BR-19-06）
	if kind == model.KindNotify && s.DedupEnabled {
		key := dedup.Key(req.Target, req.Title, req.Content, req.Link)
		ok, retry, count := e.dedup.Allow(key, time.Now(), s.DedupWindow, s.DedupMax)
		if !ok {
			m := e.baseMessage(req, model.KindSuppressed, waitLevel, applied, start)
			m.Status = model.StatusRejected
			m.DedupHash = key
			m.ChannelTotal = 0
			if !s.LogContent {
				m.Content = ""
			}
			if err := e.st.InsertMessage(context.WithoutCancel(ctx), m); err != nil {
				e.log.Error("写入被抑制消息失败", "err", err)
			}
			return Outcome{
				Status:     429,
				ErrCode:    CodeDuplicate,
				ErrMsg:     fmt.Sprintf("duplicate suppressed (%d/%ds)", count+1, int(s.DedupWindow.Seconds())),
				RequestID:  m.ID,
				RetryAfter: int(retry.Seconds()),
			}
		}
	}

	// 6) 解析 target（单次主键查询，BR-01-04）
	ref, found := snap.Targets[strings.ToLower(strings.TrimSpace(req.Target))]
	if !found {
		e.log.Warn("target 不存在", "target", clipLog(req.Target, 64),
			"source_ip", req.SourceIP, "source", req.Source, "kind", kind)
		return Outcome{Status: 404, ErrCode: CodeTargetNotFound, ErrMsg: "target not found"}
	}
	targets, disabled := resolveChannels(snap, ref)
	if len(req.OnlyChannelIDs) > 0 {
		targets, disabled = filterChannels(targets, disabled, req.OnlyChannelIDs)
		if len(targets) == 0 && len(disabled) == 0 {
			e.log.Warn("target 指定通道不存在", "target", clipLog(req.Target, 64),
				"only_channels", len(req.OnlyChannelIDs), "source_ip", req.SourceIP)
			return Outcome{Status: 404, ErrCode: CodeTargetNotFound, ErrMsg: "target channel not found"}
		}
	}
	if len(targets) == 0 {
		e.log.Warn("target 无可投递通道", "target", clipLog(req.Target, 64),
			"disabled", len(disabled), "source_ip", req.SourceIP)
		return Outcome{Status: 404, ErrCode: CodeNoEnabled, ErrMsg: "group has no enabled channel"}
	}

	// 7) 落库 messages（pending），随后进入 delivering
	m := e.baseMessage(req, kind, waitLevel, applied, start)
	m.Status = model.StatusPending
	m.ChannelTotal = len(targets) + len(disabled)
	m.TargetType = ref.Kind
	if !s.LogContent {
		m.Content = ""
	}
	insertCtx := context.WithoutCancel(ctx)
	if err := e.st.InsertMessage(insertCtx, m); err != nil {
		e.log.Error("写入消息失败", "err", err)
		return Outcome{Status: 500, ErrCode: CodeInternal, ErrMsg: "internal error"}
	}
	if err := e.st.SetMessageStatus(insertCtx, m.ID, model.StatusDelivering); err != nil {
		e.log.Error("更新消息状态失败", "err", err, "message_id", m.ID)
	}

	content := req.Content
	// ID 透传给适配器，用于派生平台侧去重键（见 adapter.Message.ID）。
	msg := adapter.Message{ID: m.ID, Title: req.Title, Content: content, Link: req.Link}

	// 8/9) 并发扇出，每个通道独立预算（BR-01-07 / BR-01-22 / BR-01-23）
	type result struct {
		deliveries []model.Delivery
		ok         bool
	}
	results := make([]result, len(targets))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	wg.Add(len(targets))
	fanCtx := context.WithoutCancel(ctx)
	for i, ch := range targets {
		go func(i int, ch *model.Channel) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					e.log.Error("通道投递 panic", "channel", ch.Name, "panic", fmt.Sprint(r))
					results[i] = result{deliveries: []model.Delivery{{
						MessageID: m.ID, ChannelID: ch.ID, ChannelName: ch.Name, ChannelType: ch.Type,
						Phase: model.PhasePrimary, Attempt: 1, Status: model.DeliveryFailed,
						ErrorCode: model.ErrCodeInternal, ErrorMsg: fmt.Sprint(r), CreatedAt: time.Now().Unix(),
					}}}
				}
			}()
			sem <- struct{}{}
			defer func() { <-sem }()
			ds := e.deliverChannel(fanCtx, snap, ch, msg, model.PhasePrimary, applied, s.RetryMax, req.BypassBucket)
			results[i] = result{deliveries: ds, ok: lastOK(ds)}
		}(i, ch)
	}
	wg.Wait()

	var all []model.Delivery
	success, failed := 0, 0
	var failedNames []string
	for i := range results {
		for j := range results[i].deliveries {
			results[i].deliveries[j].MessageID = m.ID
		}
		all = append(all, results[i].deliveries...)
		if results[i].ok {
			success++
		} else {
			failed++
			failedNames = append(failedNames, targets[i].Name)
		}
	}

	m.ChannelSuccess = success
	m.ChannelFailed = failed
	m.ChannelSkipped = len(disabled)
	// 被禁用的组内成员记 skipped，不算失败（BR-01-05）
	for _, c := range disabled {
		all = append(all, model.Delivery{
			MessageID: m.ID, ChannelID: c.ID, ChannelName: c.Name, ChannelType: c.Type,
			Phase: model.PhasePrimary, Attempt: 1, Status: model.DeliverySkipped,
			SkipReason: "channel_disabled", CreatedAt: time.Now().Unix(),
		})
	}

	out := Outcome{RequestID: m.ID}

	// 10/11) 兜底判定（D-04）
	if success == 0 && failed > 0 {
		fbName, fbOK := e.runFallback(fanCtx, snap, m, msg, targets, &all)
		if fbOK {
			m.Status = model.StatusFallbackSucceeded
			m.FallbackUsed = true
			m.FallbackChannel = fbName
			out.FallbackUsed = fbName
		} else {
			m.Status = model.StatusFailed
			if fbName != "" {
				m.FallbackChannel = fbName
			}
		}
	} else if failed == 0 {
		m.Status = model.StatusSucceeded
	} else {
		m.Status = model.StatusPartialFailed
	}

	m.DurationMS = time.Since(start).Milliseconds()
	if err := e.st.Finalize(insertCtx, m, all); err != nil {
		e.log.Error("落库投递记录失败", "err", err, "message_id", m.ID)
		out.Status, out.ErrCode, out.ErrMsg = 500, CodeInternal, "internal error"
		return out
	}
	e.markHealth(insertCtx, all)

	switch m.Status {
	case model.StatusSucceeded, model.StatusFallbackSucceeded:
		out.Status, out.ErrCode, out.ErrMsg = 200, CodeOK, "ok"
	case model.StatusPartialFailed:
		out.Status, out.ErrCode, out.ErrMsg = 207, CodePartialFailed, "partial failed: "+joinNames(failedNames, 200)
	default:
		out.Status, out.ErrCode = 500, CodeAllFailed
		if m.FallbackChannel != "" && m.FallbackUsed == false {
			out.ErrMsg = "all channels failed; fallback " + m.FallbackChannel + ": " + fallbackSummary(all)
		} else {
			out.ErrMsg = "all channels failed"
		}
	}
	e.log.Info("投递完成", "request_id", m.ID, "target", m.Target, "status", m.Status,
		"success", success, "failed", failed, "duration_ms", m.DurationMS, "fallback", m.FallbackChannel)
	return out
}

func (e *Engine) baseMessage(req Request, kind, waitLevel string, applied time.Duration, start time.Time) *model.Message {
	return &model.Message{
		ID:            store.NewID(),
		Target:        req.Target,
		WaitLevel:     waitLevel,
		WaitAppliedMS: int(applied / time.Millisecond),
		Title:         req.Title,
		Content:       req.Content,
		ContentLen:    len([]rune(req.Content)),
		Link:          req.Link,
		ContentType:   "text",
		Kind:          kind,
		RetryOf:       req.RetryOf,
		Source:        req.Source,
		SourceIP:      req.SourceIP,
		UserAgent:     req.UserAgent,
		CreatedAt:     start.Unix(),
	}
}

// runFallback 仅当全部目标失败时投递一次，不重试（BR-06-04）。
func (e *Engine) runFallback(ctx context.Context, snap *Snapshot, m *model.Message, msg adapter.Message,
	targets []*model.Channel, all *[]model.Delivery) (string, bool) {

	fbID := snap.Settings.FallbackChannelID
	if fbID == "" {
		return "", false
	}
	fb := snap.Channels[fbID]
	if fb == nil {
		chName := "fallback"
		*all = append(*all, model.Delivery{
			MessageID: m.ID, ChannelID: fbID, ChannelName: chName, Phase: model.PhaseFallback,
			Attempt: 1, Status: model.DeliverySkipped, SkipReason: "fallback_unavailable",
			CreatedAt: time.Now().Unix(),
		})
		return "", false
	}
	for _, t := range targets {
		if t.ID == fb.ID {
			*all = append(*all, model.Delivery{
				MessageID: m.ID, ChannelID: fb.ID, ChannelName: fb.Name, ChannelType: fb.Type,
				Phase: model.PhaseFallback, Attempt: 1, Status: model.DeliverySkipped,
				SkipReason: "duplicate_target", CreatedAt: time.Now().Unix(),
			})
			return fb.Name, false
		}
	}
	if !fb.Enabled {
		*all = append(*all, model.Delivery{
			MessageID: m.ID, ChannelID: fb.ID, ChannelName: fb.Name, ChannelType: fb.Type,
			Phase: model.PhaseFallback, Attempt: 1, Status: model.DeliverySkipped,
			SkipReason: "fallback_unavailable", CreatedAt: time.Now().Unix(),
		})
		return fb.Name, false
	}

	ds := e.deliverChannel(ctx, snap, fb, fallbackMessage(msg, fb.Name), model.PhaseFallback, 0, 0, false)
	for i := range ds {
		ds[i].MessageID = m.ID
		ds[i].CreatedAt = time.Now().Unix()
	}
	*all = append(*all, ds...)
	return fb.Name, lastOK(ds)
}

// fallbackMessage 在转投兜底通道的正文尾部另起一行标注来源，
// 使接收方看到的实际内容与 WebUI 投递日志展示的正文一致。
func fallbackMessage(msg adapter.Message, channelName string) adapter.Message {
	note := "—— 本条消息经兜底通道「" + channelName + "」送达 · " + time.Now().Format("2006-01-02 15:04")
	out := msg
	if strings.TrimSpace(msg.Content) == "" {
		out.Content = note
		return out
	}
	out.Content = strings.TrimRight(msg.Content, "\r\n") + "\n\n" + note
	return out
}

func resolveChannels(snap *Snapshot, ref model.TargetRef) (enabled, disabled []*model.Channel) {
	switch ref.Kind {
	case "channel":
		if c, ok := snap.Channels[ref.RefID]; ok {
			if c.Enabled {
				enabled = append(enabled, c)
			} else {
				disabled = append(disabled, c)
			}
		}
	case "group":
		seen := map[string]bool{}
		for _, cid := range snap.Members[ref.RefID] {
			c, ok := snap.Channels[cid]
			if !ok || seen[cid] {
				continue
			}
			seen[cid] = true
			if c.Enabled {
				enabled = append(enabled, c)
			} else {
				disabled = append(disabled, c)
			}
		}
	}
	return enabled, disabled
}

func filterChannels(enabled, disabled []*model.Channel, ids []string) ([]*model.Channel, []*model.Channel) {
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	var e, d []*model.Channel
	for _, c := range enabled {
		if keep[c.ID] {
			e = append(e, c)
		}
	}
	for _, c := range disabled {
		if keep[c.ID] {
			d = append(d, c)
		}
	}
	return e, d
}

func lastOK(ds []model.Delivery) bool {
	if len(ds) == 0 {
		return false
	}
	return ds[len(ds)-1].Status == model.DeliverySuccess
}

func (e *Engine) markHealth(ctx context.Context, ds []model.Delivery) {
	seen := map[string]bool{}
	for i := len(ds) - 1; i >= 0; i-- {
		d := ds[i]
		if d.Phase != model.PhasePrimary || d.ChannelID == "" || seen[d.ChannelID] {
			continue
		}
		seen[d.ChannelID] = true
		ok := d.Status == model.DeliverySuccess
		summary := ""
		if !ok {
			summary = d.ErrorMsg
		}
		if err := e.st.MarkChannelResult(ctx, d.ChannelID, ok, summary); err != nil {
			e.log.Warn("更新通道状态失败", "err", err, "channel", d.ChannelName)
		}
	}
}

// joinNames 拼接失败通道名，超过预算按「a, b, c… 等 N 个」收尾（BR-01-15）。
func joinNames(names []string, limit int) string {
	full := strings.Join(names, ", ")
	if len([]rune(full)) <= limit {
		return full
	}
	var b strings.Builder
	for i, n := range names {
		piece := n
		if i > 0 {
			piece = ", " + n
		}
		if len([]rune(b.String()+piece+"… 等 99 个")) > limit {
			return b.String() + fmt.Sprintf("… 等 %d 个", len(names)-i)
		}
		b.WriteString(piece)
	}
	return b.String()
}

func fallbackSummary(ds []model.Delivery) string {	for i := len(ds) - 1; i >= 0; i-- {
		if ds[i].Phase != model.PhaseFallback {
			continue
		}
		switch ds[i].Status {
		case model.DeliverySuccess:
			return "ok"
		case model.DeliverySkipped:
			if ds[i].SkipReason != "" {
				return "skipped: " + ds[i].SkipReason
			}
			return "skipped"
		}
		s := ds[i].ErrorMsg
		if s == "" {
			s = ds[i].ErrorCode
		}
		if r := []rune(s); len(r) > 60 {
			s = string(r[:60])
		}
		return s
	}
	return "unavailable"
}

// clipLog 截断用户可控字段，避免超长输入刷日志。
func clipLog(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
