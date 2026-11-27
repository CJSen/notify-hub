package qq

import (
	"embed"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册 QQ 的平台专属管理 API（相对命名空间）。
//
// 主程序会自动挂载为：
//
//	POST   /admin/api/providers/qq/discover/start
//	GET    /admin/api/providers/qq/discover/{id}
//	POST   /admin/api/providers/qq/discover/{id}/cancel
//	POST   /admin/api/providers/qq/qr/start
//	GET    /admin/api/providers/qq/qr/poll
//	POST   /admin/api/providers/qq/qr/cancel
//	POST   /admin/api/providers/qq/send-test
//
// 同时保留 /admin/api/qq/* 短前缀，兼容旧版前端与脚本。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /send-test", p.handleSendTest)

	r.HandleFunc("POST /discover/start", p.handleDiscoverStart)
	r.HandleFunc("GET /discover/{id}", p.handleDiscoverGet)
	r.HandleFunc("POST /discover/{id}/cancel", p.handleDiscoverCancel)

	r.HandleFunc("POST /qr/start", p.handleQRStart)
	r.HandleFunc("GET /qr/poll", p.handleQRPoll)
	r.HandleFunc("POST /qr/cancel", p.handleQRCancel)
}
