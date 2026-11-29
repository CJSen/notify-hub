// Package dingtalk 是钉钉「企业内部应用机器人」通道。
//
// 与「群自定义机器人（Webhook）」的区别：这里用 AppKey / AppSecret 换
// accessToken，再按 openConversationId（群）或 userId（单聊）投递。好处是
// 凭证只有一个、能发单聊、不受群 webhook 地址泄露即被冒充的影响；代价是
// token 要自己缓存刷新（见 dingtalk.go），且目标 id 需要从群/通讯录侧获取。
//
// 结构：plugin.go（生命周期）→ config.go（类型化配置）→ dingtalk.go（HTTP 客户端
// 与 token 缓存）→ sender.go（报文组装与错误分类）→ api.go（管理 API）
// → webui（独立管理页）。
//
// 命名约束（否则生成失败或注册失败）：
//   - 目录名 = 包名 = meta.json 的 name，匹配 ^[a-z][a-z0-9_-]{0,31}$；
//   - 包内必须有且仅有一个 func New(*contract.Env)；
//   - channel_type 全局唯一（本插件未声明，缺省等于 dingtalk）。
package dingtalk

import (
	"context"
	_ "embed"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

//go:embed meta.json
var metaJSON []byte

// Plugin 持有主程序注入的公共依赖、Sender、共享的 token 缓存客户端，
// 以及两个需要随进程收尾的后台组件：扫码注册的 Registrar、
// 群 ID 发现的 Discoverer（后者挂着 WebSocket 连接）。
type Plugin struct {
	env    *contract.Env
	meta   contract.Meta
	api    *apiClient
	sender *Sender
	reg    *Registrar
	find   *Discoverer
}

// New 是生成器要求的统一构造函数：必须且只能有一个 *contract.Env 参数，
// 参数类型必须字面写成 *contract.Env（生成器做静态文本校验，不能用 import 别名）。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "dingtalk/meta.json")
	sender := newSender(env, meta.ChannelType)
	api := sender.api // 与 Sender 共享 token 缓存：检测凭证后不必再换一次
	return &Plugin{
		env:    env,
		meta:   meta,
		api:    api,
		sender: sender,
		// 注册接口在 oapi 域、用 errcode 信封，与 apiClient 不是一套，单独持有。
		reg: NewRegistrar(env.HTTP, ""),
		// 群 ID 发现走钉钉 Stream（WebSocket），连接由 Discoverer 自己管理。
		find: NewDiscoverer(),
	}
}

// Sender 让本插件成为可投递的通道类型；没有这个方法就不会出现在新增通道的下拉里。
func (p *Plugin) Sender() adapter.Sender { return p.sender }

// DefaultConfig 补齐通道表单的默认配置项，转调 config.go 的 Defaults()。
func (p *Plugin) DefaultConfig() map[string]string { return Defaults() }

// SecretFields 声明密钥键（contract.SecretFieldsProvider）：
// 主程序据此不回填明文、更新时留空表示不修改、审计日志打码。
func (p *Plugin) SecretFields() []string { return SecretKeys() }

// Name 与 Metadata.Name 同源于 meta.json，不可能不一致。
func (p *Plugin) Name() string { return p.meta.Name }

func (p *Plugin) Metadata() contract.Metadata { return p.meta.ToMetadata() }

// Init 在 serve 路径上保证晚于 AdminKit 注入执行；本通道不需要额外初始化。
func (p *Plugin) Init(context.Context) error { return nil }

// Close 释放后台资源：扫码轮询与群监听各有后台 goroutine/连接，
// 留着它们会让进程退出时还在打钉钉。
func (p *Plugin) Close() error {
	if p.reg != nil {
		p.reg.Close()
	}
	if p.find != nil {
		p.find.Close()
	}
	return nil
}
