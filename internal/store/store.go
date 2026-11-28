package store

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const SchemaVersion = 2

var ErrNotFound = errors.New("not found")
var ErrNameTaken = errors.New("name already taken")

type Store struct {
	db *sql.DB
}

// Open 打开 SQLite（WAL + busy_timeout + 外键），单连接即单写者，规避 SQLITE_BUSY。
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func (s *Store) CurrentVersion() (int, error) {
	var v int
	err := s.db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

// Migrate 启动时自动建表；老库先备份为 .bak（NFR-C-05）。
func (s *Store) Migrate(dbPath string) error {
	v, err := s.CurrentVersion()
	if err != nil {
		return err
	}
	if v >= SchemaVersion {
		return nil
	}
	if v > 0 {
		if err := backup(dbPath); err != nil {
			return fmt.Errorf("迁移前备份失败: %w", err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("执行 schema 失败: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func backup(dbPath string) error {
	src, err := os.Open(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer src.Close()
	dst, err := os.Create(dbPath + ".bak")
	if err != nil {
		return err
	}
	defer dst.Close()
	_, err = io.Copy(dst, src)
	return err
}

// --- 小工具 ---

// Crockford Base32：去掉 I/L/O/U，避免肉眼混淆。
var idEncoding = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

const (
	idPrefix      = "NH"
	idTimeLayout  = "20060102T150405000"
	idSuffixChars = 10 // 50 bit 随机数
)

// NewID 生成可读 ID：NH + 本地时间(毫秒) + 随机后缀。
// 例如：NH20261128T122239577K7Q9X2ABCD
func NewID() string {
	buf := make([]byte, 7) // 56 bit → 12 个 base32 字符，取前 10 个
	if _, err := cryptorand.Read(buf); err != nil {
		panic(fmt.Sprintf("generate id entropy: %v", err))
	}
	return idPrefix + time.Now().Format(idTimeLayout) + idEncoding.EncodeToString(buf)[:idSuffixChars]
}

func now() int64 { return time.Now().Unix() }

func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Ping 用于 /readyz（BR-18-02）：可读写。
func (s *Store) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT 1").Scan(&n); err != nil {
		return err
	}
	// BEGIN IMMEDIATE 拿写锁后立即回滚，验证可写且不产生任何数据变更。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	return tx.Rollback()
}
