package email_smtp

import (
	"embed"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册邮件渠道的平台专属管理 API（相对命名空间）。
//
// 主程序会自动挂载为：
//
//	POST /admin/api/providers/email_smtp/probe
//	POST /admin/api/providers/email_smtp/send-test
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /probe", p.handleProbe)
	r.HandleFunc("POST /send-test", p.handleSendTest)
}
