package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/model"
)

// deliverChannel 在一个通道上完成「等令牌 → 尝试 → 重试」全过程，返回每次尝试的记录。
// 等待、请求、退避共用同一个单通道预算（BR-15-22）。
func (e *Engine) deliverChannel(ctx context.Context, snap *Snapshot, ch *model.Channel,
	msg adapter.Message, phase string, wait time.Duration, retryMax int, bypassBucket bool) []model.Delivery {

	base := model.Delivery{
		ChannelID:   ch.ID,
		ChannelName: ch.Name,
		ChannelType: ch.Type,
		Phase:       phase,
		CreatedAt:   time.Now().Unix(),
	}

	sender, ok := e.reg.Get(ch.Type)
	if !ok {
		base.Attempt = 1
		base.Status = model.DeliveryFailed
		base.ErrorCode = model.ErrCodeConfigError
		base.ErrorMsg = "未注册的通道类型: " + ch.Type
		e.logDeliverFail(ch, 1, base)
		return []model.Delivery{base}
	}
	if err := sender.Validate(ch.Config); err != nil {
		base.Attempt = 1
		base.Status = model.DeliveryFailed
		base.ErrorCode = model.ErrCodeConfigError
		base.ErrorMsg = err.Error()
		e.logDeliverFail(ch, 1, base)
		return []model.Delivery{base}
	}

	timeout := snap.Settings.ChannelTimeout
	if ch.TimeoutMS > 0 {
		timeout = time.Duration(ch.TimeoutMS) * time.Millisecond
	}
	budget := snap.Settings.ChannelBudget
	bctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	deadline, _ := bctx.Deadline()

	rate := sender.Rate().PerMinute
	if v, err := strconv.ParseFloat(strings.TrimSpace(ch.Config["rate_per_min"]), 64); err == nil && v > 0 && v < rate {
		rate = v // 仅允许调低（BR-15-11）
	}
	key := ch.Type + "|" + sender.RateKey(ch.Config)
	if sender.RateKey(ch.Config) == "" {
		key = ch.Type + "|" + ch.ID
	}
	bucket := e.buckets.Get(key, rate)

	var out []model.Delivery
	for attempt := 1; ; attempt++ {
		if bctx.Err() != nil {
			d := budgetRecord(base, attempt)
			e.logDeliverFail(ch, attempt, d)
			out = append(out, d)
			return out
		}
		waitFor := wait
		if attempt > 1 {
			waitFor = 0
		}
		if rem := time.Until(deadline); waitFor > rem {
			waitFor = rem
		}
		if waitFor < 0 {
			waitFor = 0
		}
		if bypassBucket {
			waitFor = 0
		}
		var waited time.Duration
		got := true
		if !bypassBucket {
			waited, got = bucket.Take(bctx, waitFor)
		}
		if !got {
			d := base
			d.Attempt = attempt
			d.Status = model.DeliveryFailed
			d.ErrorCode = model.ErrCodeThrottled
			d.ErrorMsg = fmt.Sprintf("本地令牌桶已空（等待 %dms 仍无令牌）", waited.Milliseconds())
			d.LatencyMS = waited.Milliseconds()
			e.logDeliverFail(ch, attempt, d)
			out = append(out, d)
			return out
		}

		remain := time.Until(deadline)
		if remain <= 0 {
			d := budgetRecord(base, attempt)
			e.logDeliverFail(ch, attempt, d)
			out = append(out, d)
			return out
		}
		attemptTimeout := timeout
		if remain < attemptTimeout {
			attemptTimeout = remain
		}
		actx, acancel := context.WithTimeout(bctx, attemptTimeout)
		start := time.Now()
		res, err := sender.Send(actx, ch.Config, msg)
		acancel()
		lat := time.Since(start).Milliseconds()
		if err == nil {
			d := base
			d.Attempt = attempt
			d.Status = model.DeliverySuccess
			d.PlatformMsgID = res.PlatformMsgID
			d.Truncated = res.Truncated
			d.LatencyMS = lat
			out = append(out, d)
			e.log.Debug("通道投递成功", "channel", ch.Name, "channel_type", ch.Type,
				"attempt", attempt, "latency_ms", lat, "platform_msg_id", res.PlatformMsgID,
				"truncated", res.Truncated)
			return out
		}

		err = normalizeErr(err, actx)
		d := base
		d.Attempt = attempt
		d.Status = model.DeliveryFailed
		d.ErrorCode = adapter.ErrorCode(err)
		d.ErrorMsg = err.Error()
		d.LatencyMS = lat
		var ae *adapter.Error
		if errors.As(err, &ae) {
			d.HTTPStatus = ae.HTTPStatus
		}
		e.logDeliverFail(ch, attempt, d)
		out = append(out, d)

		// 不可重试（config / invalid / content）立即终态（FR-05 错误分类表）
		if !errors.Is(err, adapter.ErrRetryable) || attempt > retryMax {
			return out
		}

		backoff := backoffFor(snap.Settings.RetryBackoff, attempt)
		if ra := adapter.RetryAfterOf(err); ra > 0 {
			if ra > 5*time.Second {
				return out // BR-05-04：retry_after 过大直接放弃
			}
			backoff = ra
		}
		if time.Until(deadline) <= backoff {
			out[len(out)-1].ErrorCode = model.ErrCodeBudget
			e.log.Warn("通道投递重试预算不足，放弃重试", "channel", ch.Name, "channel_type", ch.Type,
				"attempt", attempt, "error_code", model.ErrCodeBudget)
			return out
		}
		timer := time.NewTimer(backoff)
		select {
		case <-bctx.Done():
			timer.Stop()
			out[len(out)-1].ErrorCode = model.ErrCodeBudget
			e.log.Warn("通道投递重试预算不足，放弃重试", "channel", ch.Name, "channel_type", ch.Type,
				"attempt", attempt, "error_code", model.ErrCodeBudget)
			return out
		case <-timer.C:
		}
	}
}

// logDeliverFail 记录单次通道投递失败；Warn 携带摘要（截断），Debug 保留完整错误文本。
// 只记录元信息与错误，不打印消息正文。
func (e *Engine) logDeliverFail(ch *model.Channel, attempt int, d model.Delivery) {
	e.log.Warn("通道投递失败",
		"channel", ch.Name, "channel_type", ch.Type, "attempt", attempt,
		"error_code", d.ErrorCode, "http_status", d.HTTPStatus,
		"latency_ms", d.LatencyMS, "err", clipLog(d.ErrorMsg, 300))
	if d.ErrorMsg != "" {
		e.log.Debug("通道投递原始错误",
			"channel", ch.Name, "channel_type", ch.Type, "attempt", attempt,
			"error_code", d.ErrorCode, "http_status", d.HTTPStatus, "err", d.ErrorMsg)
	}
}

func budgetRecord(base model.Delivery, attempt int) model.Delivery {
	d := base
	d.Attempt = attempt
	d.Status = model.DeliveryFailed
	d.ErrorCode = model.ErrCodeBudget
	d.ErrorMsg = "单通道预算已耗尽"
	return d
}

func backoffFor(seq []time.Duration, attempt int) time.Duration {
	if len(seq) == 0 {
		return time.Second
	}
	if attempt-1 < len(seq) {
		return seq[attempt-1]
	}
	return seq[len(seq)-1]
}

// normalizeErr 把网络/超时错误纳入可重试分类，并带上清晰错误码。
func normalizeErr(err error, actx context.Context) error {
	var ae *adapter.Error
	if errors.As(err, &ae) {
		return ae
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(actx.Err(), context.DeadlineExceeded) {
		return adapter.NewError(adapter.ErrRetryable, 0, "timeout", "请求超时: "+err.Error())
	}
	if errors.Is(err, context.Canceled) {
		return adapter.NewError(adapter.ErrRetryable, 0, "canceled", err.Error())
	}
	return adapter.NewError(adapter.ErrRetryable, 0, "", err.Error())
}
