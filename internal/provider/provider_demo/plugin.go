// Package provider_demo 是最小「可用通道」模板：生命周期 + 发送能力 + 独立管理页。
// 复制本目录改名即可作为新通道的起点（meta.json 里 generate=false，不会被注册）。
//
// 接入两步：
//  1. 复制目录并改三处：目录名、包名、meta.json 的 name（生成器校验三者一致）；
//  2. go generate ./internal/provider/... && go build ./...
//
// 通道类型不需要改：meta.json 不写 channel_type 时自动等于 name，
// 只有类型要与插件标识脱钩（如 telegram → telegram_bot）才显式声明。
// 一旦有存量通道数据，再改 channel_type 等于让老数据失联。
//
// 注意：只实现 Provider（不实现 Sender()）的插件不会出现在类型下拉里，
// 因为它没有任何可投递的通道类型——那种形态只适合纯管理类插件。
//
// 命名约束（否则生成失败或注册失败）：
//   - 目录名 = 包名 = meta.json 的 name，匹配 ^[a-z][a-z0-9_-]{0,31}$；
//   - 不能占用保留名：生成器 contract / registry / gen / webui / internal / testdata，
//     注册中心 providers / api / admin / webui / static / assets（webui 两边都有）；
//   - 包内必须有且仅有一个 func New(*contract.Env)；
//   - channel_type 全局唯一（否则 adapter.Registry 会静默覆盖）。
//
// 临时停用：meta.json 的 generate 改成 false 再执行一次 go generate。
// 插件不再被注册（侧栏与「新增通道」都不出现），但代码仍参与 go build / go test——
// 这正是本模板自己的状态：不上线，但永远可编译、可测试。
package provider_demo

import (
	"context"
	_ "embed"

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
// 参数类型必须字面写成 *contract.Env（生成器做静态文本校验，不能用 import 别名）。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "provider_demo/meta.json")
	return &Plugin{
		env:    env,
		meta:   meta,
		sender: newSender(env, meta.ChannelType),
	}
}

// Sender 让本插件成为可投递的通道类型；没有这个方法就不会出现在新增通道的下拉里。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 补齐通道表单的默认配置项，转调 config.go 的 Defaults()，
// 避免「默认值写在两处、改一处忘另一处」。
func (p *Plugin) DefaultConfig() map[string]string { return Defaults() }

// SecretFields 声明密钥键（contract.SecretFieldsProvider）：
// 主程序据此不回填明文、更新时留空表示不修改、审计日志打码。
func (p *Plugin) SecretFields() []string { return SecretKeys() }

// Name 与 Metadata.Name 同源于 meta.json，不可能不一致。
func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

// Init 在 serve 路径上保证晚于 AdminKit 注入执行；需要读配置或建连接时放在这里。
func (p *Plugin) Init(context.Context) error { return nil }

// Close 释放 Init 中创建的资源，进程退出时调用。
func (p *Plugin) Close() error { return nil }
