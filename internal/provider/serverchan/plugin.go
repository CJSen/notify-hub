// Package serverchan 是 Server酱推送渠道 Provider：
//   - 消息投递（sender.go，实现 adapter.Sender，通道类型 serverchan）
//   - 通道配置解析与校验（config.go）：按 SendKey 前缀自动识别 Server酱³ / Turbo
//   - 平台专属管理 API：未保存前试发（api.go）
//   - 独立管理页面（webui/）
//
// 只依赖 contract 与基础设施，不反向依赖 engine / admin / api。
package serverchan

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

// Plugin 持有主程序注入的公共依赖与自己的 Sender。
type Plugin struct {
	env    *contract.Env
	meta   contract.Meta
	sender *Sender
}

// New 是生成器要求的统一构造函数：必须且只能有一个 *contract.Env 参数，
// 参数类型必须字面写成 *contract.Env（生成器做静态文本校验）。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "serverchan/meta.json")
	return &Plugin{
		env:    env,
		meta:   meta,
		sender: newSender(env, meta.ChannelType),
	}
}

// Sender 让本插件成为可投递的通道类型。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 补齐通道表单的默认配置项。
func (p *Plugin) DefaultConfig() map[string]string { return Defaults() }

// SecretFields 声明密钥键：send_key 已命中 internal/mask 的 *_key 规则，
// 仍显式声明一次，改名后忘记同步时由契约测试留下痕迹。
func (p *Plugin) SecretFields() []string { return SecretKeys() }

func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

func (p *Plugin) Init(context.Context) error { return nil }

func (p *Plugin) Close() error { return nil }

// WebUI 返回内嵌的管理页面资源。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
