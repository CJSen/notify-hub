// Package registry 是 Provider 注册中心：只负责实例的登记与检索，
// 不发送消息、不管理配置、不关心 WebUI 实现。
package registry

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"

	"notifyhub/internal/provider/contract"
)

// 注册错误：一律显式返回，绝不静默覆盖。
var (
	ErrNilProvider   = errors.New("registry: provider 为 nil")
	ErrEmptyName     = errors.New("registry: provider 名称为空")
	ErrInvalidName   = errors.New("registry: provider 名称不合法（需匹配 ^[a-z][a-z0-9_-]{0,31}$）")
	ErrDuplicateName = errors.New("registry: provider 名称重复")
)

// 保留名：会与公共 API / 静态资源路径冲突。
var reserved = map[string]bool{
	"providers": true,
	"api":       true,
	"admin":     true,
	"webui":     true,
	"static":    true,
	"assets":    true,
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Registry 并发安全。
type Registry struct {
	mu sync.RWMutex
	m  map[string]contract.Provider
}

func New() *Registry {
	return &Registry{m: make(map[string]contract.Provider, 8)}
}

// Register 登记 Provider，重复名称返回 ErrDuplicateName。
func (r *Registry) Register(p contract.Provider) error {
	if p == nil {
		return ErrNilProvider
	}
	name := p.Name()
	if name == "" {
		return ErrEmptyName
	}
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	if reserved[name] {
		return fmt.Errorf("%w: %q 是保留名称", ErrInvalidName, name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[name]; ok {
		return fmt.Errorf("%w: %q", ErrDuplicateName, name)
	}
	r.m[name] = p
	return nil
}

// MustRegister 供测试或主程序在启动期使用；失败直接 panic。
// 生产路径请使用 Register 以拿到可读错误。
func (r *Registry) MustRegister(p contract.Provider) {
	if err := r.Register(p); err != nil {
		panic(err)
	}
}

func (r *Registry) Get(name string) (contract.Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.m[name]
	return p, ok
}

func (r *Registry) Has(name string) bool {
	_, ok := r.Get(name)
	return ok
}

// All 按名称升序返回全部 Provider，保证导航与路由注册顺序稳定。
func (r *Registry) All() []contract.Provider {
	r.mu.RLock()
	out := make([]contract.Provider, 0, len(r.m))
	for _, p := range r.m {
		out = append(out, p)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.m)
}

// Sender 按通道类型（如 qq_bot）查找具备发送能力的 Provider。
func (r *Registry) Sender(channelType string) (contract.Provider, bool) {
	for _, p := range r.All() {
		sp, ok := p.(contract.SenderProvider)
		if !ok || sp.Sender() == nil {
			continue
		}
		if sp.Sender().Type() == channelType {
			return p, true
		}
	}
	return nil, false
}
