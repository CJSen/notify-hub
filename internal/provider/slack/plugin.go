// Package slack 是 Slack 渠道 Provider：
//   - 消息投递（sender.go，实现 adapter.Sender，通道类型 slack_bot）
//   - Web API / Incoming Webhook 客户端与错误归一（api.go）
//   - 平台专属管理 API：检测 Token、列出可投递频道、未保存前试发（handler.go）
//   - 独立管理页面（webui/）
//
// 支持两种投递方式：机器人 Token（chat.postMessage）与 Incoming Webhook。
// 只依赖 contract 与基础设施，不反向依赖 engine / admin / api。
package slack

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

// Plugin 组装 Slack 的发送能力与平台专属管理能力。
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
	meta := contract.MustParseMeta(metaJSON, "slack/meta.json")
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

// SecretFields 声明密钥键（contract.SecretFieldsProvider）：
// 主程序据此不回填明文、更新时留空表示不修改、审计日志打码。
func (p *Plugin) SecretFields() []string { return SecretKeys() }

// WebUI 返回内嵌的管理页面资源；由主程序挂到 /admin/providers/slack/。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
