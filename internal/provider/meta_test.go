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

// TestPluginIconNamedAfterProvider 保证每个带管理页的插件都有 webui/<name>.svg。
//
// 控制台按「插件名 → <name>.svg」拉取图标（见 internal/webui/dist/app.js 的 loadProviderIcons），
// 文件名或目录一旦对不上，图标就静默退化成通用插头图标且没有任何报错——这条测试就是那个兜底。
func TestPluginIconNamedAfterProvider(t *testing.T) {
	metas := scanPluginMeta(t)
	for name := range metas {
		webuiDir := filepath.Join(name, "webui")
		if _, err := os.Stat(filepath.Join(webuiDir, "index.html")); err != nil {
			continue // 没有独立管理页面，控制台本来就拉不到图标
		}
		iconPath := filepath.Join(webuiDir, name+".svg")
		raw, err := os.ReadFile(iconPath)
		if err != nil {
			t.Errorf("%s: 缺少 %s（图标文件名必须与插件名一致）: %v", name, iconPath, err)
			continue
		}
		if len(strings.TrimSpace(string(raw))) == 0 {
			t.Errorf("%s: %s 是空文件", name, iconPath)
		}
	}
}

// TestPluginDocsButtonNotHandwritten 保证「查看文档」按钮由公共 plugin.js 注入，
// 插件 index.html 不再各写一份——复制模板后 href 里的插件名忘改就会跳错文档，
// 且没有任何运行时报错。这条测试把约定变成 CI 闸门。
func TestPluginDocsButtonNotHandwritten(t *testing.T) {
	metas := scanPluginMeta(t)
	for name := range metas {
		path := filepath.Join(name, "webui", "index.html")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue // 没有独立管理页的插件不检查
		}
		body := string(raw)
		if strings.Contains(body, "btn-doc") || strings.Contains(body, `/#/platforms/`) {
			t.Errorf("%s: %s 仍在手写「查看文档」按钮，应由 /assets/plugin.js 统一注入", name, path)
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

// hasHan 报告 s 是否含中日韩统一表意文字。
func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// TestPluginMetaHasEnglish 保证所有含中文的展示字段都有英文覆盖。
//
// 展示字段（display_name / short_name / description）由后端按 ?lang= 下发，
// 前端不再查词表——所以漏写 i18n.en 不会再有任何兜底，英文界面会直接露出
// 中文。这条测试就是那个「兜底」：CI 跑 go test 时拦住。
func TestPluginMetaHasEnglish(t *testing.T) {
	metas := scanPluginMeta(t)
	for name, m := range metas {
		en := m.ToMetadata().Localized("en")
		cases := []struct{ field, raw, got string }{
			{"display_name", m.DisplayName, en.DisplayName},
			{"short_name", m.ShortName, en.ShortName},
			{"description", m.Description, en.Description},
		}
		for _, c := range cases {
			if hasHan(c.raw) && hasHan(c.got) {
				t.Errorf("%s/meta.json: %s 含中文但缺 i18n.en 覆盖（英文界面会露出中文）\n  %s", name, c.field, c.raw)
			}
		}
		// 反向检查：英文覆盖块里不该残留中文
		if hasHan(en.DisplayName) || hasHan(en.Description) {
			t.Errorf("%s/meta.json: i18n.en 里仍有中文", name)
		}
	}
}
