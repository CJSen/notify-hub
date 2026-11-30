package discord

import (
	"embed"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册 Discord 的平台专属管理 API（相对命名空间）。
//
// 主程序会自动挂载为：
//
//	POST /admin/api/providers/discord/bot/check
//	POST /admin/api/providers/discord/channels
//	POST /admin/api/providers/discord/send-test
//
// 同时保留 /admin/api/discord/* 短前缀。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /bot/check", p.handleBotCheck)
	r.HandleFunc("POST /channels", p.handleChannels)
	r.HandleFunc("POST /send-test", p.handleSendTest)
}
