package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"notifyhub/internal/provider/contract"
)

// 基础设施目录，不是插件。
var nonPluginDirs = map[string]bool{
	"contract": true,
	"registry": true,
	"gen":      true,
	"webui":    true,
	"internal": true,
	"testdata": true,
}

// 扫描 internal/provider 下的插件目录，返回 目录名 → 解析后的 meta。
func scanPluginMeta(t *testing.T) map[string]contract.Meta {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读取 provider 目录失败: %v", err)
	}
	out := map[string]contract.Meta{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || nonPluginDirs[name] {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(name, "*.go"))
		hasSource := false
		for _, f := range files {
			if !strings.HasSuffix(f, "_test.go") {
				hasSource = true
				break
			}
		}
		if !hasSource {
			continue // 纯资源目录
		}

		raw, err := os.ReadFile(filepath.Join(name, "meta.json"))
		if err != nil {
			t.Fatalf("%s: 缺少 meta.json（插件身份与是否收录都由它决定）: %v", name, err)
		}
		m, err := contract.ParseMeta(raw)
		if err != nil {
			t.Fatalf("%s/meta.json: %v", name, err)
		}
		if m.Name != name {
			t.Fatalf("%s/meta.json 的 name = %q，与目录名不一致", name, m.Name)
		}
		out[name] = m
	}
	if len(out) == 0 {
		t.Fatal("没有扫描到任何插件目录")
	}
	return out
}

// TestPluginMetaFiles 保证每个插件目录都有合法 meta.json，且 name 等于目录名。
// 生成器有同样的校验；这里再加一层，让 CI 在忘记 go generate 时也能拦住。
func TestPluginMetaFiles(t *testing.T) {
	metas := scanPluginMeta(t)
	t.Logf("扫描到 %d 个插件: %v", len(metas), keysOf(metas))
}

// TestRegisterGenMatchesMeta 保证 register_gen.go 与 meta.json 的 generate 开关一致：
// 开了却没注册、或关了却仍在注册，都会在这里暴露。
func TestRegisterGenMatchesMeta(t *testing.T) {
	metas := scanPluginMeta(t)
	raw, err := os.ReadFile("register_gen.go")
	if err != nil {
		t.Fatalf("读取 register_gen.go 失败（是否忘了 go generate？）: %v", err)
	}
	src := string(raw)
	for name, m := range metas {
		// 只匹配 import 行里的带引号路径，避免命中「未注册」注释块。
		imported := strings.Contains(src, `"notifyhub/internal/provider/`+name+`"`)
		switch {
		case m.GenerateEnabled() && !imported:
			t.Errorf("%s: meta.json 为 generate=true，但 register_gen.go 未收录（请执行 go generate ./internal/provider/...）", name)
		case !m.GenerateEnabled() && imported:
			t.Errorf("%s: meta.json 为 generate=false，但 register_gen.go 仍然收录（请执行 go generate ./internal/provider/...）", name)
		}
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
