package telegram

import (
	"embed"

	"notifyhub/internal/provider/contract"
)

//go:embed webui
var webuiFS embed.FS

// RegisterRoutes 注册 Telegram 的平台专属管理 API（相对命名空间）。
//
// 主程序会自动挂载为：
//
//	POST /admin/api/providers/telegram/bot/check
//	POST /admin/api/providers/telegram/chats
//	POST /admin/api/providers/telegram/send-test
//
// 同时保留 /admin/api/telegram/* 短前缀。
func (p *Plugin) RegisterRoutes(r contract.Router) {
	r.HandleFunc("POST /bot/check", p.handleBotCheck)
	r.HandleFunc("POST /chats", p.handleChats)
	r.HandleFunc("POST /send-test", p.handleSendTest)
}
