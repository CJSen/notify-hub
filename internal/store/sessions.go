package store

import (
	"context"
	"database/sql"
	"errors"
)

type Session struct {
	ID        string
	ExpiresAt int64
	IP        string
	UserAgent string
	CreatedAt int64
}

func (s *Store) CreateSession(ctx context.Context, sess Session) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions(id,expires_at,ip,user_agent,created_at) VALUES(?,?,?,?,?)`,
		sess.ID, sess.ExpiresAt, nullStr(sess.IP), nullStr(sess.UserAgent), sess.CreatedAt)
	return err
}

func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var v Session
	var ip, ua sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id,expires_at,ip,user_agent,created_at FROM sessions WHERE id=?`, id).
		Scan(&v.ID, &v.ExpiresAt, &ip, &ua, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	v.IP, v.UserAgent = ip.String, ua.String
	return v, err
}

func (s *Store) TouchSession(ctx context.Context, id string, expiresAt int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET expires_at=? WHERE id=?`, expiresAt, id)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
	return err
}

// DeleteAllSessions 用于改密后立即踢掉所有会话（BR-10-09）。
func (s *Store) DeleteAllSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}

func (s *Store) CleanupSessions(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
