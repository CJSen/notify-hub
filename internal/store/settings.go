package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"notifyhub/internal/model"
)

// EnsureDefaults 只在缺失时补默认值，不覆盖已有配置。
func (s *Store) EnsureDefaults(ctx context.Context) error {
	def := model.Defaults()
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for k, v := range def {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
				 ON CONFLICT(key) DO NOTHING`, k, v, now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) LoadSettingsRaw(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, COALESCE(value,'') FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string, 32)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SaveSettings 写入若干键并在同一事务内把 config_version +1（BR-16-02）。
func (s *Store) SaveSettings(ctx context.Context, kv map[string]string) error {
	if len(kv) == 0 {
		return nil
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for k, v := range kv {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
				 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
				k, v, now()); err != nil {
				return err
			}
		}
		return bumpVersion(ctx, tx)
	})
}

func bumpVersion(ctx context.Context, tx *sql.Tx) error {
	var cur string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(value,'0') FROM settings WHERE key='config_version'`).Scan(&cur)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(cur), 10, 64)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO settings(key,value,updated_at) VALUES('config_version',?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		strconv.FormatInt(n+1, 10), now())
	return err
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(value,'') FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	return s.SaveSettings(ctx, map[string]string{key: value})
}

// TouchTokenUsage 记录调用 Token 的最后使用时间/IP 与累计次数（BR-02-06）。
func (s *Store) TouchTokenUsage(ctx context.Context, ip string) error {
	ts := now()
	stmts := []struct {
		key string
		val string
	}{
		{"token_last_used_at", strconv.FormatInt(ts, 10)},
		{"token_last_used_ip", ip},
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
			 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			st.key, st.val, ts); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key,value,updated_at) VALUES('token_call_count','1',?)
		 ON CONFLICT(key) DO UPDATE SET value=CAST(CAST(value AS INTEGER)+1 AS TEXT), updated_at=excluded.updated_at`,
		ts)
	return err
}
