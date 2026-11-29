package dingtalk

import (
	"embed"
	"io/fs"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册本插件专属的管理 API（相对命名空间）。
// 主程序会自动加上方法、前缀、会话与 CSRF 包装，挂载为：
//
//	POST /admin/api/providers/dingtalk/verify
//	POST /admin/api/providers/dingtalk/send-test
//	POST /admin/api/providers/dingtalk/register/start
//	GET  /admin/api/providers/dingtalk/register/{id}
//	POST /admin/api/providers/dingtalk/register/{id}/cancel
//	POST /admin/api/providers/dingtalk/discover/start
//	GET  /admin/api/providers/dingtalk/discover/{id}
//	POST /admin/api/providers/dingtalk/discover/{id}/cancel
//
// 路由必须显式带 method，否则启动即失败（contract.Router 的硬性约定）。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /verify", p.handleVerify)
	r.HandleFunc("POST /send-test", p.handleSendTest)

	// 扫码创建应用（device flow）：start 出码，get 轮询状态，cancel 收尾。
	r.HandleFunc("POST /register/start", p.handleRegisterStart)
	r.HandleFunc("GET /register/{id}", p.handleRegisterGet)
	r.HandleFunc("POST /register/{id}/cancel", p.handleRegisterCancel)

	// 群 ID 自动发现：临时连 Stream，收到群消息就带回 conversationId。
	r.HandleFunc("POST /discover/start", p.handleDiscoverStart)
	r.HandleFunc("GET /discover/{id}", p.handleDiscoverGet)
	r.HandleFunc("POST /discover/{id}/cancel", p.handleDiscoverCancel)
}

// WebUI 返回内嵌的管理页资源根目录；返回 nil 表示不提供独立页面。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
