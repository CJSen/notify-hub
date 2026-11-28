package store

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"notifyhub/internal/model"
)

// MessageFilter 对应投递日志页的筛选条件（FR-14）。
type MessageFilter struct {
	From     int64
	To       int64
	Target   string
	Status   string // ok / partial_failed / failed / rejected
	Kind     string // 空 = notify + manual_retry + probe
	Source   string
	Q        string
	Page     int
	PageSize int
}

func (f MessageFilter) where() (string, []any) {
	var cond []string
	var args []any
	cond = append(cond, "created_at >= ?", "created_at < ?")
	args = append(args, f.From, f.To)

	switch f.Kind {
	case "":
		// 兜底自检（probe）也属于投递日志，默认可见，便于核对自检是否真的发出。
		// 成功率 / 兜底触发率等统计仍只统计 notify + manual_retry。
		cond = append(cond, "kind IN ('notify','manual_retry','probe')")
	case "all":
	default:
		cond = append(cond, "kind = ?")
		args = append(args, f.Kind)
	}
	switch f.Status {
	case "":
	case "ok":
		cond = append(cond, "status IN ('succeeded','fallback_succeeded')")
	default:
		cond = append(cond, "status = ?")
		args = append(args, f.Status)
	}
	if f.Target != "" {
		cond = append(cond, "target = ? COLLATE NOCASE")
		args = append(args, f.Target)
	}
	if f.Source != "" {
		cond = append(cond, "COALESCE(source,'') = ?")
		args = append(args, f.Source)
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		cond = append(cond, "(id LIKE ? OR target LIKE ?)")
		args = append(args, q+"%", "%"+q+"%")
	}
	return strings.Join(cond, " AND "), args
}

const msgCols = `id,target,COALESCE(target_type,''),COALESCE(wait_level,''),COALESCE(wait_applied_ms,0),
 COALESCE(title,''),COALESCE(content,''),COALESCE(content_len,0),COALESCE(link,''),COALESCE(content_type,'text'),
 kind,COALESCE(retry_of,''),COALESCE(source,''),COALESCE(dedup_hash,''),status,channel_total,channel_success,
 channel_failed,channel_skipped,fallback_used,COALESCE(fallback_channel_id,''),COALESCE(source_ip,''),
 COALESCE(user_agent,''),COALESCE(duration_ms,0),recover_count,created_at,COALESCE(finished_at,0)`

func scanMessageRow(sc interface{ Scan(...any) error }, m *model.Message) error {
	var fb int
	err := sc.Scan(&m.ID, &m.Target, &m.TargetType, &m.WaitLevel, &m.WaitAppliedMS, &m.Title, &m.Content,
		&m.ContentLen, &m.Link, &m.ContentType, &m.Kind, &m.RetryOf, &m.Source, &m.DedupHash, &m.Status,
		&m.ChannelTotal, &m.ChannelSuccess, &m.ChannelFailed, &m.ChannelSkipped, &fb, &m.FallbackChannel,
		&m.SourceIP, &m.UserAgent, &m.DurationMS, &m.RecoverCount, &m.CreatedAt, &m.FinishedAt)
	m.FallbackUsed = fb == 1
	return err
}

// ListMessages 分页查询投递日志，按时间倒序（BR-14-05）。
func (s *Store) ListMessages(ctx context.Context, f MessageFilter) ([]model.Message, int, error) {
	where, args := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	size := f.PageSize
	if size <= 0 || size > 200 {
		size = 50
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	q := `SELECT ` + msgCols + ` FROM messages WHERE ` + where + ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]model.Message, 0, size)
	for rows.Next() {
		var m model.Message
		if err := scanMessageRow(rows, &m); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// RecentMessages 供 CSV 导出（≤10000 行，BR-14-07）。
func (s *Store) RecentMessages(ctx context.Context, f MessageFilter, limit int) ([]model.Message, error) {
	where, args := f.where()
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+msgCols+` FROM messages WHERE `+where+` ORDER BY created_at DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		var m model.Message
		if err := scanMessageRow(rows, &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// StreamMessages 按筛选条件逐行回调，不设行数上限（CSV 全量导出用）。
func (s *Store) StreamMessages(ctx context.Context, f MessageFilter, fn func(model.Message) error) error {
	where, args := f.where()
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+msgCols+` FROM messages WHERE `+where+` ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m model.Message
		if err := scanMessageRow(rows, &m); err != nil {
			return err
		}
		if err := fn(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Overview 首页看板指标（BR-18-03），口径见 10.2：排除 probe / suppressed。
type Overview struct {
	Messages         int     `json:"messages"`
	Succeeded        int     `json:"succeeded"`
	PartialFailed    int     `json:"partial_failed"`
	Failed           int     `json:"failed"`
	FallbackOK       int     `json:"fallback_succeeded"`
	Rejected         int     `json:"rejected"`
	Deliveries       int     `json:"deliveries"`
	DeliverySuccess  int     `json:"delivery_success"`
	DeliveryFailed   int     `json:"delivery_failed"`
	DeliverySkipped  int     `json:"delivery_skipped"`
	FallbackTriggers int     `json:"fallback_triggers"`
	P50MS            int64   `json:"p50_ms"`
	P95MS            int64   `json:"p95_ms"`
	SuccessRate      float64 `json:"success_rate"`
}

func (s *Store) OverviewStats(ctx context.Context, from, to int64) (Overview, error) {
	var o Overview
	row := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*),
		 COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='partial_failed' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='fallback_succeeded' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='rejected' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(fallback_used),0)
		 FROM messages
		 WHERE created_at>=? AND created_at<? AND kind IN ('notify','manual_retry')`, from, to)
	if err := row.Scan(&o.Messages, &o.Succeeded, &o.PartialFailed, &o.Failed, &o.FallbackOK, &o.Rejected,
		&o.FallbackTriggers); err != nil {
		return o, err
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT d.status, COUNT(*) FROM deliveries d
		 JOIN messages m ON m.id=d.message_id
		 WHERE d.created_at>=? AND d.created_at<? AND m.kind IN ('notify','manual_retry')
		 GROUP BY d.status`, from, to)
	if err != nil {
		return o, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return o, err
		}
		o.Deliveries += n
		switch st {
		case model.DeliverySuccess:
			o.DeliverySuccess = n
		case model.DeliveryFailed:
			o.DeliveryFailed = n
		case model.DeliverySkipped:
			o.DeliverySkipped = n
		}
	}
	rows.Close()

	// 成功率 = 成功 delivery ÷ (成功 + 失败)，排除 skipped（10.2）
	if denom := o.DeliverySuccess + o.DeliveryFailed; denom > 0 {
		o.SuccessRate = float64(o.DeliverySuccess) / float64(denom) * 100
	} else {
		o.SuccessRate = 100
	}

	drows, err := s.db.QueryContext(ctx,
		`SELECT duration_ms FROM messages
		 WHERE created_at>=? AND created_at<? AND kind IN ('notify','manual_retry') AND duration_ms IS NOT NULL
		 ORDER BY duration_ms LIMIT 50000`, from, to)
	if err != nil {
		return o, err
	}
	var ds []int64
	for drows.Next() {
		var d int64
		if err := drows.Scan(&d); err != nil {
			drows.Close()
			return o, err
		}
		ds = append(ds, d)
	}
	drows.Close()
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	o.P50MS = percentile(ds, 50)
	o.P95MS = percentile(ds, 95)
	return o, nil
}

func percentile(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p / 100)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

type TrendPoint struct {
	Label    string `json:"label"`
	Succeeded int   `json:"succeeded"`
	Partial  int    `json:"partial"`
	Failed   int    `json:"failed"`
	Fallback int    `json:"fallback"`
}

// Trend 按小时/天聚合。bucket 取 hour 或 day。
func (s *Store) Trend(ctx context.Context, from, to int64, bucket string) ([]TrendPoint, error) {
	format := "%Y-%m-%d"
	if bucket == "hour" {
		format = "%Y-%m-%d %H"
	}
	q := `SELECT strftime('` + format + `', created_at, 'unixepoch', 'localtime') AS b,
		 COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='partial_failed' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='fallback_succeeded' THEN 1 ELSE 0 END),0)
		 FROM messages
		 WHERE created_at>=? AND created_at<? AND kind IN ('notify','manual_retry')
		 GROUP BY b ORDER BY b`
	rows, err := s.db.QueryContext(ctx, q, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrendPoint
	for rows.Next() {
		var p TrendPoint
		if err := rows.Scan(&p.Label, &p.Succeeded, &p.Partial, &p.Failed, &p.Fallback); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type ChannelFailure struct {
	ChannelName string `json:"channel_name"`
	ChannelType string `json:"channel_type"`
	Count       int    `json:"count"`
	ErrorCode   string `json:"error_code"`
	ErrorMsg    string `json:"error_msg"`
}

// TopFailingChannels 近 N 天失败最多的通道（首页 Top 3）。
func (s *Store) TopFailingChannels(ctx context.Context, from, to int64, limit int) ([]ChannelFailure, error) {
	if limit <= 0 {
		limit = 3
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.channel_name, d.channel_type, COUNT(*) AS c,
		   (SELECT error_code FROM deliveries x WHERE x.channel_id=d.channel_id AND x.status='failed'
		      AND x.created_at>=? AND x.created_at<? ORDER BY x.created_at DESC LIMIT 1),
		   (SELECT error_msg FROM deliveries x WHERE x.channel_id=d.channel_id AND x.status='failed'
		      AND x.created_at>=? AND x.created_at<? ORDER BY x.created_at DESC LIMIT 1)
		 FROM deliveries d JOIN messages m ON m.id=d.message_id
		 WHERE d.status='failed' AND d.created_at>=? AND d.created_at<?
		   AND COALESCE(d.phase,'primary')='primary' AND m.kind IN ('notify','manual_retry')
		 GROUP BY d.channel_id, d.channel_name, d.channel_type
		 ORDER BY c DESC LIMIT ?`,
		from, to, from, to, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelFailure
	for rows.Next() {
		var c ChannelFailure
		var code, msg sql.NullString
		if err := rows.Scan(&c.ChannelName, &c.ChannelType, &c.Count, &code, &msg); err != nil {
			return nil, err
		}
		c.ErrorCode, c.ErrorMsg = code.String, msg.String
		out = append(out, c)
	}
	return out, rows.Err()
}

type ChannelRate struct {
	Success int `json:"success"`
	Failed  int `json:"failed"`
}

// ChannelRates 返回 channel_id → 成功/失败计数（默认近 7 天）。
func (s *Store) ChannelRates(ctx context.Context, from int64) (map[string]ChannelRate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT COALESCE(channel_id,''),
		 COALESCE(SUM(CASE WHEN status='success' THEN 1 ELSE 0 END),0),
		 COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0)
		 FROM deliveries WHERE created_at>=? AND phase='primary' GROUP BY channel_id`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ChannelRate{}
	for rows.Next() {
		var id string
		var r ChannelRate
		if err := rows.Scan(&id, &r.Success, &r.Failed); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

type TokenCall struct {
	CreatedAt int64  `json:"created_at"`
	IP        string `json:"ip"`
	Source    string `json:"source"`
	Status    string `json:"status"`
	MessageID string `json:"message_id"`
}

// TokenRecentCalls 最近 10 次调用来源（FR-12 / BR-12-02）。
func (s *Store) TokenRecentCalls(ctx context.Context, limit int) ([]TokenCall, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT created_at, COALESCE(source_ip,''), COALESCE(source,''), status, id
		 FROM messages WHERE kind IN ('notify','manual_retry') ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TokenCall
	for rows.Next() {
		var t TokenCall
		if err := rows.Scan(&t.CreatedAt, &t.IP, &t.Source, &t.Status, &t.MessageID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RetriesOf 返回由该消息触发的重发记录 id（BR-22-03）。
func (s *Store) RetriesOf(ctx context.Context, messageID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE retry_of=? ORDER BY created_at`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type AuditRow struct {
	ID         string `json:"id"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	ObjectType string `json:"object_type"`
	ObjectID   string `json:"object_id"`
	BeforeJSON string `json:"before_json"`
	AfterJSON  string `json:"after_json"`
	IP         string `json:"ip"`
	UserAgent  string `json:"user_agent"`
	CreatedAt  int64  `json:"created_at"`
}

func (s *Store) ListAudit(ctx context.Context, objectType, actor string, from, to int64, limit int) ([]AuditRow, error) {
	var cond []string
	var args []any
	if objectType != "" {
		cond = append(cond, "object_type = ?")
		args = append(args, objectType)
	}
	if actor != "" {
		cond = append(cond, "actor = ?")
		args = append(args, actor)
	}
	if from > 0 {
		cond = append(cond, "created_at >= ?")
		args = append(args, from)
	}
	if to > 0 {
		cond = append(cond, "created_at < ?")
		args = append(args, to)
	}
	where := "1=1"
	if len(cond) > 0 {
		where = strings.Join(cond, " AND ")
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,actor,action,COALESCE(object_type,''),COALESCE(object_id,''),COALESCE(before_json,''),
		 COALESCE(after_json,''),COALESCE(ip,''),COALESCE(user_agent,''),created_at
		 FROM audit_logs WHERE `+where+` ORDER BY created_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var a AuditRow
		if err := rows.Scan(&a.ID, &a.Actor, &a.Action, &a.ObjectType, &a.ObjectID, &a.BeforeJSON,
			&a.AfterJSON, &a.IP, &a.UserAgent, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
