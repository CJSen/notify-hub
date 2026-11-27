// Package provider 汇总所有通知渠道插件：具体实现分布在子目录中，
// 注册代码 register_gen.go 由 gen-providers 扫描生成，无需手工维护列表。
//
// 新增一个 Provider：
//  1. 新建 internal/provider/<name>/ 目录，实现 contract.Provider 与 func New(env *contract.Env)；
//  2. 需要独立管理页面时实现 contract.AdminProvider，前端资源放到该目录的 webui/ 下；
//  3. 执行 go generate ./internal/provider/... 后重新编译。
package provider

//go:generate go run ./gen
