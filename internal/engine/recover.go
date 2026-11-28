package engine

import (
	"context"
	"fmt"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/model"
)

const recoverLimit = 3

// RecoverPending 进程重启后继续投递 pending/delivering 消息（G-06 / BR-09-02）。
func (e *Engine) RecoverPending(ctx context.Context) {
	msgs, err := e.st.PendingMessages(ctx, 100)
	if err != nil {
		e.log.Error("读取待恢复消息失败", "err", err)
		return
	}
	if len(msgs) == 0 {
		return
	}
	e.log.Warn("发现未完成消息，开始恢复投递", "count", len(msgs))
	for _, m := range msgs {
		e.recoverOne(ctx, m)
	}
}

func (e *Engine) recoverOne(ctx context.Context, m model.Message) {
	start := time.Now()
	if m.RecoverCount >= recoverLimit {
		m.Status = model.StatusFailed
		m.DurationMS = 0
		if err := e.st.Finalize(ctx, &m, nil); err != nil {
			e.log.Error("标记恢复超限失败", "err", err, "message_id", m.ID)
		}
		e.log.Error("消息恢复次数超限，转 failed", "message_id", m.ID, "recover_count", m.RecoverCount)
		return
	}
	if err := e.st.IncRecoverCount(ctx, m.ID); err != nil {
		e.log.Error("更新恢复计数失败", "err", err, "message_id", m.ID)
	}
	m.RecoverCount++

	snap := e.Snapshot()
	ref, ok := snap.Targets[toLower(m.Target)]
	if !ok {
		ds := []model.Delivery{{
			MessageID: m.ID, ChannelID: m.FallbackChannel, Phase: model.PhasePrimary, Attempt: 1,
			Status: model.DeliveryFailed, SkipReason: "target_missing", ErrorCode: model.ErrCodeInvalidTarget,
			ErrorMsg: "恢复时目标已不存在", CreatedAt: time.Now().Unix(),
		}}
		m.Status = model.StatusFailed
		_ = e.st.Finalize(ctx, &m, ds)
		return
	}
	targets, _ := resolveChannels(snap, ref)
	if len(targets) == 0 {
		m.Status = model.StatusFailed
		_ = e.st.Finalize(ctx, &m, nil)
		return
	}
	if m.Content == "" {
		// 日志脱敏模式下正文不可恢复，只能判失败
		m.Status = model.StatusFailed
		_ = e.st.Finalize(ctx, &m, nil)
		e.log.Warn("消息正文未入库，无法恢复投递", "message_id", m.ID)
		return
	}

	msg := adapter.Message{ID: m.ID, Title: m.Title, Content: m.Content, Link: m.Link}
	ds := make([]model.Delivery, 0, len(targets))
	success, failed := 0, 0
	for _, ch := range targets {
		got := e.deliverChannel(ctx, snap, ch, msg, model.PhasePrimary, snap.Settings.WaitNormal, snap.Settings.RetryMax, false)
		for i := range got {
			got[i].MessageID = m.ID
		}
		ds = append(ds, got...)
		if lastOK(got) {
			success++
		} else {
			failed++
		}
	}
	m.ChannelTotal = len(targets)
	m.ChannelSuccess = success
	m.ChannelFailed = failed
	m.DurationMS = time.Since(start).Milliseconds()
	switch {
	case success == len(targets):
		m.Status = model.StatusSucceeded
	case success > 0:
		m.Status = model.StatusPartialFailed
	default:
		m.Status = model.StatusFailed
	}
	if err := e.st.Finalize(ctx, &m, ds); err != nil {
		e.log.Error("恢复投递落库失败", "err", err, "message_id", m.ID)
	}
	e.log.Warn("消息已恢复投递", "message_id", m.ID, "status", m.Status, "recover_count", m.RecoverCount)
}

func toLower(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

var _ = fmt.Sprint
