package admin

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/engine"
	"notifyhub/internal/model"
	"notifyhub/internal/store"
)

type messageDTO struct {
	ID              string `json:"id"`
	Target          string `json:"target"`
	TargetType      string `json:"target_type"`
	WaitLevel       string `json:"wait_level"`
	WaitAppliedMS   int    `json:"wait_applied_ms"`
	Title           string `json:"title"`
	Content         string `json:"content"`
	ContentLen      int    `json:"content_len"`
	Link            string `json:"link"`
	ContentType     string `json:"content_type"`
	Kind            string `json:"kind"`
	RetryOf         string `json:"retry_of"`
	Source          string `json:"source"`
	Status          string `json:"status"`
	ChannelTotal    int    `json:"channel_total"`
	ChannelSuccess  int    `json:"channel_success"`
	ChannelFailed   int    `json:"channel_failed"`
	ChannelSkipped  int    `json:"channel_skipped"`
	FallbackUsed    bool   `json:"fallback_used"`
	FallbackChannel string `json:"fallback_channel"`
	FallbackName    string `json:"fallback_name"`
	SourceIP        string `json:"source_ip"`
	UserAgent       string `json:"user_agent"`
	DurationMS      int64  `json:"duration_ms"`
	CreatedAt       int64  `json:"created_at"`
	FinishedAt      int64  `json:"finished_at"`
}

type deliveryDTO struct {
	ID            string `json:"id"`
	ChannelID     string `json:"channel_id"`
	ChannelName   string `json:"channel_name"`
	ChannelType   string `json:"channel_type"`
	Phase         string `json:"phase"`
	Attempt       int    `json:"attempt"`
	Status        string `json:"status"`
	SkipReason    string `json:"skip_reason"`
	HTTPStatus    int    `json:"http_status"`
	PlatformMsgID string `json:"platform_msg_id"`
	ErrorCode     string `json:"error_code"`
	ErrorMsg      string `json:"error_msg"`
	LatencyMS     int64  `json:"latency_ms"`
	Truncated     bool   `json:"truncated"`
	CreatedAt     int64  `json:"created_at"`
}

func (s *Server) dto(m model.Message, names map[string]string) messageDTO {
	return messageDTO{
		ID: m.ID, Target: m.Target, TargetType: m.TargetType, WaitLevel: m.WaitLevel,
		WaitAppliedMS: m.WaitAppliedMS, Title: m.Title, Content: m.Content, ContentLen: m.ContentLen,
		Link: m.Link, ContentType: m.ContentType, Kind: m.Kind, RetryOf: m.RetryOf, Source: m.Source,
		Status: m.Status, ChannelTotal: m.ChannelTotal, ChannelSuccess: m.ChannelSuccess,
		ChannelFailed: m.ChannelFailed, ChannelSkipped: m.ChannelSkipped, FallbackUsed: m.FallbackUsed,
		FallbackChannel: m.FallbackChannel, FallbackName: names[m.FallbackChannel],
		SourceIP: m.SourceIP, UserAgent: m.UserAgent, DurationMS: m.DurationMS,
		CreatedAt: m.CreatedAt, FinishedAt: m.FinishedAt,
	}
}

// parseRange 把页面上的 range 参数换成时间区间（默认今天，本地时区）。
func parseRange(r *http.Request) (int64, int64) {
	now := time.Now()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch r.URL.Query().Get("range") {
	case "7d":
		return now.AddDate(0, 0, -7).Unix(), now.Unix() + 1
	case "30d":
		return now.AddDate(0, 0, -30).Unix(), now.Unix() + 1
	case "custom":
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
		if to == 0 {
			to = now.Unix() + 1
		}
		return from, to
	default:
		return startOfDay.Unix(), startOfDay.AddDate(0, 0, 1).Unix()
	}
}

func (s *Server) messageFilter(r *http.Request) store.MessageFilter {
	from, to := parseRange(r)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	return store.MessageFilter{
		From: from, To: to,
		Target: strings.TrimSpace(r.URL.Query().Get("target")),
		Status: r.URL.Query().Get("status"),
		Kind:   r.URL.Query().Get("kind"),
		Source: r.URL.Query().Get("source"),
		Q:      strings.TrimSpace(r.URL.Query().Get("q")),
		Page:   page, PageSize: size,
	}
}

func (s *Server) handleMessageList(w http.ResponseWriter, r *http.Request, _ store.Session) {
	f := s.messageFilter(r)
	list, total, err := s.st.ListMessages(r.Context(), f)
	if err != nil {
		s.fail(w, 500, "查询日志失败")
		return
	}
	names := s.channelNameMap(r)
	items := make([]messageDTO, 0, len(list))
	for _, m := range list {
		items = append(items, s.dto(m, names))
	}
	size := f.PageSize
	if size <= 0 {
		size = 50
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	s.ok(w, map[string]any{"items": items, "total": total, "page": page, "page_size": size,
		"from": f.From, "to": f.To})
}

func (s *Server) channelNameMap(r *http.Request) map[string]string {
	chans, _ := s.st.ListChannels(r.Context())
	out := make(map[string]string, len(chans))
	for _, c := range chans {
		out[c.ID] = c.Name
	}
	return out
}

func (s *Server) handleMessageGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	m, err := s.st.GetMessage(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "消息不存在")
		return
	}
	ds, _ := s.st.RecentDeliveries(ctx, m.ID)
	names := s.channelNameMap(r)
	deliveries := make([]deliveryDTO, 0, len(ds))
	for _, d := range ds {
		deliveries = append(deliveries, deliveryDTO{
			ID: d.ID, ChannelID: d.ChannelID, ChannelName: d.ChannelName, ChannelType: d.ChannelType,
			Phase: d.Phase, Attempt: d.Attempt, Status: d.Status, SkipReason: d.SkipReason,
			HTTPStatus: d.HTTPStatus, PlatformMsgID: d.PlatformMsgID, ErrorCode: d.ErrorCode,
			ErrorMsg: d.ErrorMsg, LatencyMS: d.LatencyMS, Truncated: d.Truncated, CreatedAt: d.CreatedAt,
		})
	}
	// 关联的重发记录（本条消息触发的重发）
	related, _ := s.st.RetriesOf(ctx, m.ID)
	s.ok(w, map[string]any{
		"message":    s.dto(m, names),
		"deliveries": deliveries,
		"retries":    related,
		"can_retry":  m.Status == model.StatusFailed || m.Status == model.StatusPartialFailed || m.Status == model.StatusFallbackSucceeded,
	})
}

type retryReq struct {
	Scope string `json:"scope"` // failed | all
}

func (s *Server) handleMessageRetry(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	var b retryReq
	_ = decodeJSON(w, r, &b)
	if b.Scope == "" {
		b.Scope = "failed"
	}
	m, err := s.st.GetMessage(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, 404, "消息不存在")
		return
	}
	if strings.TrimSpace(m.Content) == "" && m.ContentLen > 0 {
		s.fail(w, 400, "该消息未记录正文（log_content 已关闭），无法重发")
		return
	}
	var only []string
	if b.Scope == "failed" {
		ds, _ := s.st.RecentDeliveries(ctx, m.ID)
		last := map[string]model.Delivery{}
		for _, d := range ds {
			if d.Phase == model.PhasePrimary && d.ChannelID != "" {
				last[d.ChannelID] = d
			}
		}
		for id, d := range last {
			if d.Status == model.DeliveryFailed {
				only = append(only, id)
			}
		}
		if len(only) == 0 {
			s.fail(w, 400, "没有需要重发的失败通道")
			return
		}
	}
	out := s.eng.Notify(ctx, engine.Request{
		Target: m.Target, Title: m.Title, Content: m.Content, Link: m.Link,
		Wait: "normal", Kind: model.KindManualRetry, RetryOf: m.ID,
		Source: "webui", SourceIP: s.clientIP(r), UserAgent: r.UserAgent(),
		OnlyChannelIDs: only,
	})
	if out.Status == 404 {
		s.fail(w, 400, "目标通道已不存在，无法重发")
		return
	}
	s.audit(ctx, "webui", "message.retry", "message", m.ID, "", out.RequestID, r)
	s.ok(w, map[string]any{
		"status": out.Status, "errcode": out.ErrCode, "errmsg": out.ErrMsg,
		"request_id": out.RequestID, "scope": b.Scope,
	})
}

func (s *Server) handleMessageExport(w http.ResponseWriter, r *http.Request, _ store.Session) {
	f := s.messageFilter(r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="notify-hub-logs-%s.csv"`, time.Now().Format("20060102-1504")))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // Excel UTF-8 BOM
	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{"时间", "request_id", "target", "状态", "成功", "失败", "跳过", "耗时ms", "来源", "兜底", "kind"})
	// 全量流式导出：不再限制 10000 行，避免大结果一次性载入内存。
	err := s.st.StreamMessages(r.Context(), f, func(m model.Message) error {
		return cw.Write([]string{
			time.Unix(m.CreatedAt, 0).Format("2006-01-02 15:04:05"), m.ID, m.Target, m.Status,
			strconv.Itoa(m.ChannelSuccess), strconv.Itoa(m.ChannelFailed), strconv.Itoa(m.ChannelSkipped),
			strconv.FormatInt(m.DurationMS, 10), m.Source, m.FallbackChannel, m.Kind,
		})
	})
	if err != nil {
		s.log.Warn("导出 CSV 中断", "err", err)
	}
}

func engineRequest(target, content, kind, ip, ua string) engine.Request {
	return engine.Request{Target: target, Content: content, Kind: kind, Wait: "normal",
		Source: "webui", SourceIP: ip, UserAgent: ua}
}
