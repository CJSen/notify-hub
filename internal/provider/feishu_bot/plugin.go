// Package feishu_bot 是飞书企业自建应用机器人通道。
//
// 与「自定义机器人（群 Webhook）」的区别：这里用 App ID / App Secret 换
// tenant_access_token，再按 open_id / chat_id / 邮箱投递。好处是能给单聊发消息、
// 能扫一次码直接创建应用并拿到凭证；代价是 token 要自己缓存刷新（见 feishu.go）。
//
// 结构：plugin.go（生命周期）→ config.go（类型化配置）→ feishu.go（HTTP 客户端
// 与 token 缓存）→ sender.go（投递与错误分类）→ register.go（扫码创建应用）
// → chats.go（列出机器人所在的群）→ api.go（管理 API）→ webui（独立管理页）。
//
// 命名约束（否则生成失败或注册失败）：
//   - 目录名 = 包名 = meta.json 的 name，匹配 ^[a-z][a-z0-9_-]{0,31}$；
//   - 包内必须有且仅有一个 func New(*contract.Env)；
//   - channel_type 全局唯一（本插件未声明，缺省等于 feishu_bot）。
package feishu_bot

import (
	"context"
	_ "embed"

	"notifyhub/internal/adapter"
	"notifyhub/internal/provider/contract"
)

//go:embed meta.json
var metaJSON []byte

// Plugin 持有主程序注入的公共依赖、Sender 与创建器。
type Plugin struct {
	env    *contract.Env
	meta   contract.Meta
	api    *apiClient
	sender *Sender
	reg    *Registrar
}

// New 是生成器要求的统一构造函数：必须且只能有一个 *contract.Env 参数，
// 参数类型必须字面写成 *contract.Env（生成器做静态文本校验，不能用 import 别名）。
func New(env *contract.Env) contract.Provider {
	if env == nil {
		env = &contract.Env{}
	}
	meta := contract.MustParseMeta(metaJSON, "feishu_bot/meta.json")
	sender := newSender(env, meta.ChannelType)
	return &Plugin{
		env:    env,
		meta:   meta,
		api:    sender.api, // 与 Sender 共用 token 缓存，列群与投递不会重复换 token
		sender: sender,
		reg:    NewRegistrar(env.HTTP, sender.api.base),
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

// Init 在 serve 路径上保证晚于 AdminKit 注入执行。
func (p *Plugin) Init(context.Context) error { return nil }

// Close 结束所有进行中的扫码任务，进程退出时调用。
func (p *Plugin) Close() error {
	if p.reg != nil {
		p.reg.Close()
	}
	return nil
}
