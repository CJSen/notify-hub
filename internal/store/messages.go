package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"notifyhub/internal/model"
)

func (s *Store) InsertMessage(ctx context.Context, m *model.Message) error {
	if m.ID == "" {
		m.ID = NewID()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = now()
	}
	if m.ContentType == "" {
		m.ContentType = "text"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages(id,target,target_type,wait_level,wait_applied_ms,title,content,content_len,link,
			content_type,kind,retry_of,source,dedup_hash,status,channel_total,source_ip,user_agent,recover_count,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.Target, m.TargetType, m.WaitLevel, m.WaitAppliedMS, m.Title, m.Content, m.ContentLen, m.Link,
		m.ContentType, m.Kind, nullStr(m.RetryOf), nullStr(m.Source), nullStr(m.DedupHash), m.Status,
		m.ChannelTotal, nullStr(m.SourceIP), nullStr(m.UserAgent), m.RecoverCount, m.CreatedAt)
	return err
}

func (s *Store) SetMessageStatus(ctx context.Context, id, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET status=? WHERE id=?`, status, id)
	return err
}

// Finalize 一次性写入全部投递记录并落终态，扇出 goroutine 不直接写库（BR-01-22）。
func (s *Store) Finalize(ctx context.Context, m *model.Message, ds []model.Delivery) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for _, d := range ds {
			if d.ID == "" {
				d.ID = NewID()
			}
			if d.CreatedAt == 0 {
				d.CreatedAt = now()
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO deliveries(id,message_id,channel_id,channel_name,channel_type,phase,attempt,status,
				 skip_reason,http_status,platform_msg_id,error_code,error_msg,latency_ms,truncated,created_at)
				 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				d.ID, d.MessageID, d.ChannelID, d.ChannelName, d.ChannelType, d.Phase, d.Attempt, d.Status,
				nullStr(d.SkipReason), d.HTTPStatus, nullStr(d.PlatformMsgID), nullStr(d.ErrorCode),
				nullStr(trunc(d.ErrorMsg, 500)), d.LatencyMS, boolInt(d.Truncated), d.CreatedAt); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE messages SET status=?, channel_total=?, channel_success=?, channel_failed=?, channel_skipped=?,
			 fallback_used=?, fallback_channel_id=?, duration_ms=?, finished_at=? WHERE id=?`,
			m.Status, m.ChannelTotal, m.ChannelSuccess, m.ChannelFailed, m.ChannelSkipped,
			boolInt(m.FallbackUsed), nullStr(m.FallbackChannel), m.DurationMS, now(), m.ID)
		return err
	})
}

func (s *Store) GetMessage(ctx context.Context, id string) (model.Message, error) {
	var m model.Message
	var retryOf, source, dedup, fbCh, ip, ua sql.NullString
	var fbUsed int
	err := s.db.QueryRowContext(ctx,
		`SELECT id,target,COALESCE(target_type,''),COALESCE(wait_level,''),COALESCE(wait_applied_ms,0),
		 COALESCE(title,''),COALESCE(content,''),COALESCE(content_len,0),COALESCE(link,''),COALESCE(content_type,'text'),
		 kind,retry_of,source,dedup_hash,status,channel_total,channel_success,channel_failed,channel_skipped,
		 fallback_used,fallback_channel_id,source_ip,user_agent,COALESCE(duration_ms,0),recover_count,created_at,COALESCE(finished_at,0)
		 FROM messages WHERE id=?`, id).
		Scan(&m.ID, &m.Target, &m.TargetType, &m.WaitLevel, &m.WaitAppliedMS, &m.Title, &m.Content, &m.ContentLen,
			&m.Link, &m.ContentType, &m.Kind, &retryOf, &source, &dedup, &m.Status, &m.ChannelTotal, &m.ChannelSuccess,
			&m.ChannelFailed, &m.ChannelSkipped, &fbUsed, &fbCh, &ip, &ua, &m.DurationMS, &m.RecoverCount,
			&m.CreatedAt, &m.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.RetryOf, m.Source, m.DedupHash = retryOf.String, source.String, dedup.String
	m.FallbackChannel, m.SourceIP, m.UserAgent = fbCh.String, ip.String, ua.String
	m.FallbackUsed = fbUsed == 1
	return m, err
}

// PendingMessages 供启动时崩溃恢复（BR-09-02）。
func (s *Store) PendingMessages(ctx context.Context, limit int) ([]model.Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE status IN ('pending','delivering') ORDER BY created_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]model.Message, 0, len(ids))
	for _, id := range ids {
		m, err := s.GetMessage(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *Store) IncRecoverCount(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET recover_count=recover_count+1 WHERE id=?`, id)
	return err
}

// RecentDeliveries 用于 CLI 排查。
func (s *Store) RecentDeliveries(ctx context.Context, messageID string) ([]model.Delivery, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,message_id,COALESCE(channel_id,''),COALESCE(channel_name,''),COALESCE(channel_type,''),phase,attempt,
		 status,COALESCE(skip_reason,''),COALESCE(http_status,0),COALESCE(platform_msg_id,''),COALESCE(error_code,''),
		 COALESCE(error_msg,''),COALESCE(latency_ms,0),COALESCE(truncated,0),created_at
		 FROM deliveries WHERE message_id=? ORDER BY created_at`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Delivery
	for rows.Next() {
		var d model.Delivery
		var tr int
		if err := rows.Scan(&d.ID, &d.MessageID, &d.ChannelID, &d.ChannelName, &d.ChannelType, &d.Phase, &d.Attempt,
			&d.Status, &d.SkipReason, &d.HTTPStatus, &d.PlatformMsgID, &d.ErrorCode, &d.ErrorMsg, &d.LatencyMS,
			&tr, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Truncated = tr == 1
		out = append(out, d)
	}
	return out, rows.Err()
}

// Cleanup 按保留期删除过期日志（FR-15 BR-15-07）。
func (s *Store) Cleanup(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays).Unix()
	res, err := s.db.ExecContext(ctx, `DELETE FROM deliveries WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM messages WHERE created_at < ?`, cutoff); err != nil {
		return n, err
	}
	return n, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
