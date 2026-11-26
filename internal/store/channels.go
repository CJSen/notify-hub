package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"notifyhub/internal/model"
)

type ChannelInput struct {
	Name      string
	Type      string
	ConfigEnc []byte
	Enabled   bool
	TimeoutMS int      // 0 = 用全局
	GroupIDs  []string // nil = 保持原成员关系；非 nil = 覆盖（BR-11-11）
}

// GroupRef 用于通道详情里展示所属分组。
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const channelCols = `id,name,type,COALESCE(config_enc,''),enabled,COALESCE(timeout_ms,0),status,
 COALESCE(state,''),COALESCE(last_ok_at,0),COALESCE(last_error,''),COALESCE(last_error_at,0),
 COALESCE(probe_last_at,0),COALESCE(probe_last_status,''),created_at,updated_at`

func scanChannel(sc interface{ Scan(...any) error }) (model.Channel, error) {
	var c model.Channel
	var enabled int
	err := sc.Scan(&c.ID, &c.Name, &c.Type, &c.ConfigEnc, &enabled, &c.TimeoutMS, &c.Status,
		&c.State, &c.LastOKAt, &c.LastError, &c.LastErrorAt, &c.ProbeLastAt, &c.ProbeLastStatus,
		&c.CreatedAt, &c.UpdatedAt)
	c.Enabled = enabled == 1
	return c, err
}

func (s *Store) ListChannels(ctx context.Context) ([]model.Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelCols+` FROM channels WHERE deleted_at IS NULL ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChannel(ctx context.Context, id string) (model.Channel, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+channelCols+` FROM channels WHERE id=? AND deleted_at IS NULL`, id)
	c, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func (s *Store) GetChannelByName(ctx context.Context, name string) (model.Channel, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+channelCols+` FROM channels WHERE name=? COLLATE NOCASE AND deleted_at IS NULL`, name)
	c, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// CreateChannel 与 target_names 注册在同一事务（D-14）。
func (s *Store) CreateChannel(ctx context.Context, in ChannelInput) (string, error) {
	id := NewID()
	ts := now()
	var timeout any
	if in.TimeoutMS > 0 {
		timeout = in.TimeoutMS
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := claimName(ctx, tx, in.Name, "channel", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO channels(id,name,type,config_enc,enabled,timeout_ms,status,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,'ok',?,?)`,
			id, in.Name, in.Type, in.ConfigEnc, boolInt(in.Enabled), timeout, ts, ts); err != nil {
			return err
		}
		if err := setChannelGroups(ctx, tx, id, in.GroupIDs); err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
	return id, err
}

// setChannelGroups 覆盖通道的成员关系；groupIDs 为空表示不加入任何分组。
func setChannelGroups(ctx context.Context, tx *sql.Tx, channelID string, groupIDs []string) error {
	if groupIDs == nil {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE channel_id=?`, channelID); err != nil {
		return err
	}
	for i, gid := range groupIDs {
		gid = strings.TrimSpace(gid)
		if gid == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO group_members(group_id,channel_id,sort) VALUES(?,?,?)`, gid, channelID, i); err != nil {
			return ErrNotFound // 分组不存在
		}
	}
	return nil
}

// UpdateChannel 支持改名：同一事务内释放旧名、占用新名（5.11）。
func (s *Store) UpdateChannel(ctx context.Context, id string, in ChannelInput) error {
	var timeout any
	if in.TimeoutMS > 0 {
		timeout = in.TimeoutMS
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var oldName string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM channels WHERE id=? AND deleted_at IS NULL`, id).Scan(&oldName); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if !strings.EqualFold(oldName, in.Name) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM target_names WHERE name=? AND kind='channel' AND ref_id=?`, oldName, id); err != nil {
				return err
			}
			if err := claimName(ctx, tx, in.Name, "channel", id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE channels SET name=?,type=?,config_enc=?,enabled=?,timeout_ms=?,updated_at=? WHERE id=?`,
			in.Name, in.Type, in.ConfigEnc, boolInt(in.Enabled), timeout, now(), id); err != nil {
			return err
		}
		if err := setChannelGroups(ctx, tx, id, in.GroupIDs); err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

// DeleteChannel 软删除并释放名字，同时清理分组成员关系（BR-03-04 / 5.11）。
func (s *Store) DeleteChannel(ctx context.Context, id string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM channels WHERE id=? AND deleted_at IS NULL`, id).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM target_names WHERE kind='channel' AND ref_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE channel_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET deleted_at=?, updated_at=? WHERE id=?`, now(), now(), id); err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

// ChannelGroups 返回 channelID → 所属分组，供列表页展示「属于 ops、dev」。
func (s *Store) ChannelGroups(ctx context.Context) (map[string][]GroupRef, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.channel_id, g.id, g.name FROM group_members m
		 JOIN channel_groups g ON g.id = m.group_id
		 JOIN channels c ON c.id = m.channel_id AND c.deleted_at IS NULL
		 ORDER BY g.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]GroupRef{}
	for rows.Next() {
		var cid string
		var g GroupRef
		if err := rows.Scan(&cid, &g.ID, &g.Name); err != nil {
			return nil, err
		}
		out[cid] = append(out[cid], g)
	}
	return out, rows.Err()
}

// CountChannelGroups 返回引用该通道的分组数量（删除确认用，BR-03-04）。
func (s *Store) CountChannelGroups(ctx context.Context, channelID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM group_members WHERE channel_id=?`, channelID).Scan(&n)
	return n, err
}

func (s *Store) SetChannelEnabled(ctx context.Context, id string, enabled bool) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE channels SET enabled=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
			boolInt(enabled), now(), id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrNotFound
		}
		return bumpVersion(ctx, tx)
	})
}

// MarkChannelResult 记录通道健康状态（WebUI 卡片与 /targets 使用）。
func (s *Store) MarkChannelResult(ctx context.Context, id string, ok bool, errSummary string) error {
	if ok {
		_, err := s.db.ExecContext(ctx,
			`UPDATE channels SET status='ok', last_ok_at=?, last_error=NULL, updated_at=? WHERE id=?`,
			now(), now(), id)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET status='error', last_error=?, last_error_at=?, updated_at=? WHERE id=?`,
		trunc(errSummary, 200), now(), now(), id)
	return err
}

func (s *Store) SetChannelConfigEnc(ctx context.Context, id string, enc []byte) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE channels SET config_enc=?, updated_at=? WHERE id=?`, enc, now(), id)
		return err
	})
}

// claimName 往注册表里抢名字；主键冲突说明与某个组/通道重名。
func claimName(ctx context.Context, tx *sql.Tx, name, kind, refID string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO target_names(name,kind,ref_id,updated_at) VALUES(?,?,?,?)`, name, kind, refID, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
			return ErrNameTaken
		}
		return err
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
