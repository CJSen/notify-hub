package provider_demo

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
//	POST /admin/api/providers/provider_demo/probe
//	POST /admin/api/providers/provider_demo/send-test
//
// 路由必须显式带 method，否则启动即失败（contract.Router 的硬性约定）。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /probe", p.handleProbe)
	r.HandleFunc("POST /send-test", p.handleSendTest)
}

// WebUI 返回内嵌的管理页资源根目录；返回 nil 表示不提供独立页面。
// 实现了该方法后，主控的「新增通道」平台选择器才会列出本插件。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
