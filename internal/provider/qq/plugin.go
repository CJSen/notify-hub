// Package qq 是 QQ 官方机器人 Provider：
//   - 消息投递（qq.go，实现 adapter.Sender，通道类型 qq_bot）
//   - 扫码创建 / 绑定机器人（bind.go）
//   - 临时 WebSocket 抓取 openid（discover.go）
//   - 独立管理 API（handler.go / routes.go）与管理页面（webui/）
//   - botgo 的进程级日志降噪（sdklog.go）
//
// 本包只依赖 contract 与基础设施，不反向依赖 engine / admin / api。
package qq

import (
	"context"
	_ "embed"
	"io/fs"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

// metaJSON 是插件身份与展示信息的唯一来源：本包用它填 Name / Metadata，
// gen-providers 读同一个文件决定是否收录，两者不可能不一致。
//
//go:embed meta.json
var metaJSON []byte

// Plugin 组装 QQ 的发送能力与平台专属管理能力。
type Plugin struct {
	env    *contract.Env
	meta   contract.Meta
	sender *QQ
	disc   *Discoverer
	bind   *Binder
}

// New 是 Provider 的统一构造函数，由生成的注册代码调用。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "qq/meta.json")
	return &Plugin{
		env:    env,
		meta:   meta,
		sender: newSender(meta.ChannelType),
		disc:   NewDiscoverer(),
		bind:   NewBinder(env.HTTP),
	}
}

func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

// Init 关闭 botgo 自带控制台日志：SDK 会以 Info 打印完整请求/响应体（含消息正文与 openid）。
func (p *Plugin) Init(_ context.Context) error {
	Quiet()
	return nil
}

// Close 释放进行中的临时网关连接（进程退出时调用）。
func (p *Plugin) Close() error {
	p.disc.Close()
	return nil
}

// Sender 暴露发送能力；引擎只依赖 adapter.Sender。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 提供通道配置默认值（contract.ConfigDefaulter）。
func (p *Plugin) DefaultConfig() map[string]string { return Defaults() }

// WebUI 返回内嵌的管理页面资源；由主程序挂到 /admin/providers/qq/。
func (p *Plugin) WebUI() fs.FS {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return nil
	}
	return sub
}
