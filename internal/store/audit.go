package store

import (
	"context"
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

// MaskConfig 审计与日志用的脱敏快照：密钥字段一律打码。
func MaskConfig(cfg map[string]string) map[string]string {
	out := make(map[string]string, len(cfg))
	for k, v := range cfg {
		switch k {
		case "app_secret", "bot_token", "webhook_url", "token", "password", "api_key", "client_secret":
			if v != "" {
				out[k] = "***"
			} else {
				out[k] = ""
			}
		default:
			out[k] = v
		}
	}
	return out
}
