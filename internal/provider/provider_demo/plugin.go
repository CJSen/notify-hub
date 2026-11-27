// Package provider_demo 是最小「可用通道」模板：生命周期 + 发送能力 + 独立管理页。
// 复制本目录改名即可作为新通道的起点。
//
// 接入四步：
//  1. 改目录名、包名与 meta.json 的 name（三者必须一致）；
//  2. go generate ./internal/provider/...
//  3. go build ./...
//  4. 启动后出现在侧栏「渠道平台」与「新增通道」里
//
// 注意：只实现 Provider（不实现 Sender()）的插件不会出现在类型下拉里，
// 因为它没有任何可投递的通道类型——那种形态只适合纯管理类插件。
//
// 命名约束（否则生成失败或注册失败）：
//   - 目录名 = 包名 = meta.json 的 name，匹配 ^[a-z][a-z0-9_-]{0,31}$；
//   - 不能占用保留名 providers / api / admin / webui / static / assets；
//   - 包内必须有且仅有一个 func New(*contract.Env)。
//
// 临时停用：把 meta.json 的 generate 改成 false，再执行一次 go generate。
// 插件不再被注册（侧栏与「新增通道」都不出现），代码与已有通道数据全部保留，
// 改回 true 重新生成即可恢复。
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
	return &Plugin{
		env:    env,
		meta:   contract.MustParseMeta(metaJSON, "provider_demo/meta.json"),
		sender: newSender(env),
	}
}

// Sender 让本插件成为可投递的通道类型；没有这个方法就不会出现在新增通道的下拉里。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 补齐通道表单的默认配置项，键名与 Sender 读取的键保持一致。
func (p *Plugin) DefaultConfig() map[string]string {
	return map[string]string{"webhook_url": ""}
}

// Name 与 Metadata.Name 同源于 meta.json，不可能不一致。
func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

// Init 在 serve 路径上保证晚于 AdminKit 注入执行；需要读配置或建连接时放在这里。
func (p *Plugin) Init(context.Context) error { return nil }

// Close 释放 Init 中创建的资源，进程退出时调用。
func (p *Plugin) Close() error { return nil }
