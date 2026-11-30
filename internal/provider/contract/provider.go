// Package contract 定义 Provider 插件与主程序之间的唯一契约。
//
// 依赖方向（只允许自上而下）：
//
//	contract → adapter / store / secret（基础设施）
//	provider/* → contract
//	registry / engine / admin → contract 或 adapter
//
// Provider 不允许反向依赖 engine / admin / api，也不允许依赖其他 Provider。
package contract

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
)

// Metadata 是 Provider 的展示信息，供主 WebUI 自动生成渠道入口。
type Metadata struct {
	Name        string // 插件标识，与目录名一致，也是 API/UI 路径段
	DisplayName string // 显示名，如「QQ 机器人」
	ShortName   string // 徽标短名，如「QQ」
	Description string
	Version     string
	Category    string // im / mail / webhook ...（当前仅用于展示分组）
	// I18n 是按语言的展示字段覆盖表，由 meta.json 的 i18n 块透传；
	// 用 Localized(lang) 取某个语言的成品，而不是自己拼。
	I18n map[string]LocalizedLabel
}

// Localized 返回按 lang 覆盖后的 Metadata 副本，未命中或字段缺失都回退默认值。
//
// 翻译只在这里发生一次：调用方（admin 的 /providers 接口）拿到的是
// 已本地化的单值，前端直接展示即可，不必再查一次词表——避免
// 「后端已翻译 + 前端再 $t 一次」的双重查表。
//
// 语言标签按小写匹配（en-US / en-us 等价），与前端 NH_LANG() 的取值约定一致。
func (m Metadata) Localized(lang string) Metadata {
	if len(m.I18n) == 0 {
		return m
	}
	ov, ok := m.I18n[strings.ToLower(strings.TrimSpace(lang))]
	if !ok {
		return m
	}
	if ov.DisplayName != "" {
		m.DisplayName = ov.DisplayName
	}
	if ov.ShortName != "" {
		m.ShortName = ov.ShortName
	}
	if ov.Description != "" {
		m.Description = ov.Description
	}
	return m
}

// Provider 是所有平台适配模块必须实现的接口。
type Provider interface {
	Name() string
	Metadata() Metadata
	// Init 在主程序完成依赖注入后调用一次；可做 SDK 日志降噪等一次性设置。
	Init(ctx context.Context) error
	Close() error
}

// SenderProvider 具备消息发送能力：发送语义复用 adapter.Sender，
// 引擎只认 adapter.Sender，不认识 Provider。
type SenderProvider interface {
	Provider
	Sender() adapter.Sender
}

// AdminProvider 拥有自己的管理 API 与独立 WebUI。
// 实现该接口的 Provider 会被主程序自动挂载：
//
//	管理 API  /admin/api/providers/<name>/*（并兼容 /admin/api/<name>/* 短前缀）
//	管理页面  /admin/providers/<name>/
type AdminProvider interface {
	Provider
	// RegisterRoutes 注册相对命名空间的路由，如 "POST /discover/start"。
	// 主程序负责加上前缀、鉴权与 CSRF 包装。
	RegisterRoutes(r Router)
	// WebUI 返回内嵌的前端资源根目录；返回 nil 表示没有独立管理页面。
	WebUI() fs.FS
}

// ConfigDefaulter 可选：Provider 为通道配置提供默认值（仅补齐缺省项）。
type ConfigDefaulter interface {
	DefaultConfig() map[string]string
}

// SecretFieldsProvider 可选：声明通道配置里哪些键属于密钥。
//
// 主程序据此做三件事：配置接口不回填明文、更新时该键留空表示「不修改」、
// 审计日志打码。internal/mask 已覆盖常见命名（token / *_secret / *_key 等），
// 只有命名不落规则时才必须实现本接口；实现方式返回键名列表，不要返回值。
type SecretFieldsProvider interface {
	Provider
	SecretFields() []string
}

// Router 抽象出主程序使用的 HTTP 路由能力（http.ServeMux）。
//
// pattern 必须显式带 HTTP 方法，形如 "GET /discover/{id}"。
// 不带方法的路由会被主程序拒绝并导致启动失败：省略方法在 ServeMux 中等于
// 不限制方法，会让状态变更接口被 GET 触发。
type Router interface {
	HandleFunc(pattern string, h http.HandlerFunc)
}

// AdminKit 由主程序注入的公共管理能力，保证插件继承统一认证、审计与响应格式。
type AdminKit struct {
	// Guard 包装需要登录 + CSRF 校验的处理器。
	Guard func(http.HandlerFunc) http.HandlerFunc
	// OK / Fail 输出统一 JSON 响应：{"ok":true,"data":...} / {"ok":false,"error":...}
	OK         func(w http.ResponseWriter, data any)
	Fail       func(w http.ResponseWriter, status int, msg string)
	DecodeJSON func(w http.ResponseWriter, r *http.Request, dst any) bool
	Audit      func(ctx context.Context, actor, action, objType, objID, before, after string, r *http.Request)
	ClientIP   func(r *http.Request) string
}

// Ready 报告 AdminKit 的核心能力是否已全部注入。
// 主程序用它做启动期断言，避免插件在 Init 阶段拿到半初始化的管理端。
func (k AdminKit) Ready() bool {
	return k.Guard != nil && k.OK != nil && k.Fail != nil &&
		k.DecodeJSON != nil && k.Audit != nil && k.ClientIP != nil
}

// Env 是主程序注入给 Provider 的全部公共依赖。
// Provider 不自行创建数据库连接、不自行读取主密钥。
type Env struct {
	Store   *store.Store
	Keyring *secret.Keyring
	HTTP    *http.Client
	Log     *slog.Logger
	DataDir string
	Version string
	// Admin 由主程序在 Provider 构造完成之后、Init 之前注入（serve 路径）。
	// 依赖方向是 admin → engine → senders → provider，无法在构造期就绪，
	// 因此 New / 字段初始化阶段不得访问 Admin；Init 及之后可安全使用。
	// CLI 子命令不创建管理端，Admin 保持零值，插件不应假设其可用。
	Admin AdminKit
}
