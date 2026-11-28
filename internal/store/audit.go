package store

import (
	"context"

	"notifyhub/internal/mask"
)

type AuditEntry struct {
	Actor      string
	Action     string
	ObjectType string
	ObjectID   string
	BeforeJSON string
	AfterJSON  string
	IP         string
	UserAgent  string
}

func (s *Store) InsertAudit(ctx context.Context, e AuditEntry) error {
	_, err := s.db.ExecContext(context.WithoutCancel(ctx),
		`INSERT INTO audit_logs(id,actor,action,object_type,object_id,before_json,after_json,ip,user_agent,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		NewID(), e.Actor, e.Action, nullStr(e.ObjectType), nullStr(e.ObjectID),
		nullStr(e.BeforeJSON), nullStr(e.AfterJSON), nullStr(e.IP), nullStr(e.UserAgent), now())
	return err
}

// MaskConfig 审计与日志用的脱敏快照。
// 规则集中在 internal/mask：密钥与凭证型地址（webhook_url 等）一律打码。
func MaskConfig(cfg map[string]string) map[string]string { return mask.Redact(cfg) }

// MaskConfigWith 在基础规则之外，额外打码插件显式声明的密钥字段
// （contract.SecretFieldsProvider），用于审计里保留可读的其余配置。
func MaskConfigWith(cfg map[string]string, extra []string) map[string]string {
	return mask.RedactWith(cfg, extra)
}
