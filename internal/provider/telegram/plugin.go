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
	_ "embed"
	"io/fs"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// metaJSON 是插件身份与展示信息的唯一来源，gen-providers 读同一个文件决定是否收录。
//
//go:embed meta.json
var metaJSON []byte

// Plugin 组装 Telegram 的发送能力与平台专属管理能力。
type Plugin struct {
	env    *contract.Env
	meta   contract.Meta
	sender *Sender
}

// New 是 Provider 的统一构造函数，由生成的注册代码调用。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "telegram/meta.json")
	return &Plugin{env: env, meta: meta, sender: newSender(env, meta.ChannelType)}
}

func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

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
