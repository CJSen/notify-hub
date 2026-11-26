package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"notifyhub/internal/model"
)

func (s *Store) ListGroups(ctx context.Context) ([]model.Group, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,name,COALESCE(description,''),created_at,updated_at FROM channel_groups ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Group
	for rows.Next() {
		var g model.Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Description, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 成员一次性捞出，避免 N+1
	members := map[string][]string{}
	mrows, err := s.db.QueryContext(ctx,
		`SELECT group_id, channel_id FROM group_members ORDER BY group_id, sort`)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid, cid string
		if err := mrows.Scan(&gid, &cid); err != nil {
			return nil, err
		}
		members[gid] = append(members[gid], cid)
	}
	for i := range out {
		out[i].MemberIDs = members[out[i].ID]
	}
	return out, mrows.Err()
}

func (s *Store) GetGroup(ctx context.Context, id string) (model.Group, error) {
	var g model.Group
	err := s.db.QueryRowContext(ctx,
		`SELECT id,name,COALESCE(description,''),created_at,updated_at FROM channel_groups WHERE id=?`, id).
		Scan(&g.ID, &g.Name, &g.Description, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return g, ErrNotFound
	}
	if err != nil {
		return g, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT channel_id FROM group_members WHERE group_id=? ORDER BY sort`, id)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return g, err
		}
		g.MemberIDs = append(g.MemberIDs, cid)
	}
	return g, rows.Err()
}

func (s *Store) CreateGroup(ctx context.Context, name, description string) (string, error) {
	id := NewID()
	ts := now()
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := claimName(ctx, tx, name, "group", id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO channel_groups(id,name,description,created_at,updated_at) VALUES(?,?,?,?,?)`,
			id, name, description, ts, ts)
		if err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
	return id, err
}

func (s *Store) UpdateGroup(ctx context.Context, id, name, description string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM channel_groups WHERE id=?`, id).Scan(&old); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if old != name {
			if _, err := tx.ExecContext(ctx, `DELETE FROM target_names WHERE kind='group' AND ref_id=?`, id); err != nil {
				return err
			}
			if err := claimName(ctx, tx, name, "group", id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE channel_groups SET name=?,description=?,updated_at=? WHERE id=?`, name, description, now(), id)
		if err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

// SetGroupMembers 覆盖分组成员（FR-13），同一事务内生效。
func (s *Store) SetGroupMembers(ctx context.Context, groupID string, channelIDs []string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id=?`, groupID); err != nil {
			return err
		}
		for i, cid := range channelIDs {
			cid = strings.TrimSpace(cid)
			if cid == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO group_members(group_id,channel_id,sort) VALUES(?,?,?)`, groupID, cid, i); err != nil {
				return ErrNotFound
			}
		}
		return bumpVersion(ctx, tx)
	})
}

// DeleteGroup 只删组与成员关系，不删通道（BR-03-03）。
func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM channel_groups WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM target_names WHERE kind='group' AND ref_id=?`, id); err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

func (s *Store) AddGroupMember(ctx context.Context, groupID, channelID string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var sort int
		_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort),0)+1 FROM group_members WHERE group_id=?`, groupID).Scan(&sort)
		_, err := tx.ExecContext(ctx,
			`INSERT INTO group_members(group_id,channel_id,sort) VALUES(?,?,?) ON CONFLICT DO NOTHING`,
			groupID, channelID, sort)
		if err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

func (s *Store) RemoveGroupMember(ctx context.Context, groupID, channelID string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id=? AND channel_id=?`, groupID, channelID)
		if err != nil {
			return err
		}
		return bumpVersion(ctx, tx)
	})
}

// ResolveTarget 单次主键查询解析 target（BR-01-04，禁止先查组再查通道）。
func (s *Store) ResolveTarget(ctx context.Context, name string) (model.TargetRef, error) {
	var ref model.TargetRef
	err := s.db.QueryRowContext(ctx,
		`SELECT kind, ref_id FROM target_names WHERE name=? COLLATE NOCASE`, name).Scan(&ref.Kind, &ref.RefID)
	if errors.Is(err, sql.ErrNoRows) {
		return ref, ErrNotFound
	}
	return ref, err
}

// TargetNames 一次性取全部注册名，用于内存快照。
func (s *Store) TargetNames(ctx context.Context) (map[string]model.TargetRef, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, kind, ref_id FROM target_names`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]model.TargetRef{}
	for rows.Next() {
		var name string
		var ref model.TargetRef
		if err := rows.Scan(&name, &ref.Kind, &ref.RefID); err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = ref
	}
	return out, rows.Err()
}

// NameOwner 用于冲突提示「名称已被分组 xxx 占用」。
func (s *Store) NameOwner(ctx context.Context, name string) (kind, refID string, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT kind, ref_id FROM target_names WHERE name=? COLLATE NOCASE`, name).Scan(&kind, &refID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return kind, refID, err
}
