package serverchan

import (
	"embed"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册本插件专属的管理 API（相对命名空间）。
// 主程序会自动加上方法、前缀、会话与 CSRF 包装，挂载为：
//
//	POST /admin/api/providers/serverchan/send-test
//
// 路由必须显式带 method，否则启动即失败（contract.Router 的硬性约定）。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /send-test", p.handleSendTest)
}
