// Package telegram 是 Telegram Bot API 渠道 Provider：
//   - 消息投递（sender.go，实现 adapter.Sender，通道类型 telegram_bot）
//   - Bot API 客户端与错误归一（api.go）
//   - 平台专属管理 API：检测 Bot、拉取 chat_id、未保存前试发（handler.go）
//   - 独立管理页面（webui/）
//
// 只依赖 contract 与基础设施，不反向依赖 engine / admin / api。
package telegram

import (
	"context"
	"io/fs"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

const (
	// Name 是插件标识，同时决定管理 API 与页面路径段。
	Name = "telegram"
	// Version 是插件版本。
	Version = "1.0.0"
)

// Plugin 组装 Telegram 的发送能力与平台专属管理能力。
type Plugin struct {
	env    *contract.Env
	sender *Sender
}

// New 是 Provider 的统一构造函数，由生成的注册代码调用。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	return &Plugin{env: env, sender: newSender(env)}
}

func (p *Plugin) Name() string { return Name }

func (p *Plugin) Metadata() contract.Metadata {
	return contract.Metadata{
		Name:        Name,
		DisplayName: "Telegram",
		ShortName:   "TG",
		Description: "Telegram 机器人（Bot API）消息通知",
		Version:     Version,
		Category:    "im",
	}
}

func (p *Plugin) Init(context.Context) error { return nil }
func (p *Plugin) Close() error               { return nil }

// Sender 暴露发送能力；引擎只依赖 adapter.Sender。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 提供通道配置默认值（contract.ConfigDefaulter）。
func (p *Plugin) DefaultConfig() map[string]string { return Defaults() }

// WebUI 返回内嵌的管理页面资源；由主程序挂到 /admin/providers/telegram/。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
