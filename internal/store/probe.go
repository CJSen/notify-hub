package store

import (
	"context"
)

type ProbeRecord struct {
	ID          string `json:"id"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	Trigger     string `json:"trigger"` // schedule / manual / startup
	Status      string `json:"status"`  // ok / failed / skipped / missed
	LatencyMS   int64  `json:"latency_ms"`
	ErrorCode   string `json:"error_code"`
	ErrorMsg    string `json:"error_msg"`
	MessageID   string `json:"message_id"`
	CreatedAt   int64  `json:"created_at"`
}

func (s *Store) InsertProbe(ctx context.Context, p *ProbeRecord) error {
	if p.ID == "" {
		p.ID = NewID()
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO probe_history(id,channel_id,channel_name,trigger,status,latency_ms,error_code,error_msg,message_id,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		p.ID, nullStr(p.ChannelID), nullStr(p.ChannelName), p.Trigger, p.Status, p.LatencyMS,
		nullStr(p.ErrorCode), nullStr(trunc(p.ErrorMsg, 500)), nullStr(p.MessageID), p.CreatedAt)
	return err
}

func (s *Store) ListProbes(ctx context.Context, limit int) ([]ProbeRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,COALESCE(channel_id,''),COALESCE(channel_name,''),trigger,status,COALESCE(latency_ms,0),
		 COALESCE(error_code,''),COALESCE(error_msg,''),COALESCE(message_id,''),created_at
		 FROM probe_history ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProbeRecord
	for rows.Next() {
		var p ProbeRecord
		if err := rows.Scan(&p.ID, &p.ChannelID, &p.ChannelName, &p.Trigger, &p.Status, &p.LatencyMS,
			&p.ErrorCode, &p.ErrorMsg, &p.MessageID, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastProbeOK 返回该通道最近一次自检成功时间，0 表示从未成功。
func (s *Store) LastProbeOK(ctx context.Context, channelID string) (int64, error) {
	var ts int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(created_at),0) FROM probe_history WHERE channel_id=? AND status='ok'`, channelID).Scan(&ts)
	return ts, err
}

// ConsecutiveProbeFailures 返回该通道自最近一次成功之后的连续失败次数。
func (s *Store) ConsecutiveProbeFailures(ctx context.Context, channelID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM probe_history
		 WHERE channel_id=? AND status='failed'
		   AND created_at > COALESCE((SELECT MAX(created_at) FROM probe_history WHERE channel_id=? AND status='ok'),0)`,
		channelID, channelID).Scan(&n)
	return n, err
}

// SetChannelProbe 记录通道自检时间与结果（channels.probe_last_*）。
func (s *Store) SetChannelProbe(ctx context.Context, channelID, status string, at int64) error {
	if at == 0 {
		at = now()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET probe_last_at=?, probe_last_status=? WHERE id=?`, at, status, channelID)
	return err
}
