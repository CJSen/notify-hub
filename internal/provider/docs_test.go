package provider

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"notifyhub/internal/provider/contract"
	"notifyhub/internal/provider/registry"
)

// platformDocLink 提取文档里的站内互链，用于校验它们指向已注册的插件。
var platformDocLink = regexp.MustCompile(`/docs/platforms/([a-z0-9_-]+)\.html`)

// TestPluginDocsPresentAndBilingual 保证每个带管理页的插件都自带接入文档。
//
// 文档随插件走（<插件>/webui/docs.html），由 webui.DocsHandler 注入的 resolver 读取，
// 对外 URL 仍是 /docs/platforms/<name>.html。这条测试卡住三种搬家后遗症：
// 漏文件（平台接入页少一个入口）、漏双语块（英文界面露出中文）、互链指向打不开的文档。
// 互链按 registry 而非目录校验：generate=false 的模板目录存在，但 DocsHandler 查不到，
// 指向它的链接会 404。
func TestPluginDocsPresentAndBilingual(t *testing.T) {
	metas := scanPluginMeta(t)
	reg := registry.New()
	if err := RegisterAll(reg, nil); err != nil {
		t.Fatalf("注册 Provider 失败: %v", err)
	}
	reachable := make(map[string]bool, reg.Len())
	for _, p := range reg.All() {
		reachable[p.Name()] = true
	}

	for name := range metas {
		webuiDir := filepath.Join(name, "webui")
		if _, err := os.Stat(filepath.Join(webuiDir, "index.html")); err != nil {
			continue // 没有独立管理页的插件不要求文档
		}
		path := filepath.Join(webuiDir, contract.DocsFileName)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: 缺少 %s —— 文档站与平台接入页会少一个入口: %v", name, path, err)
			continue
		}
		body := string(raw)
		for _, want := range []string{
			`class="doc-main"`,   // 控制台按 main.doc-main 抽取正文注入浮层
			`data-doc-lang="zh"`, // 中文正文块
			`data-doc-lang="en"`, // 英文正文块
			"data-title-en",      // 英文标题，docs.js 用它恢复 <title>
			"<h1",                // 浮层标题取 h1
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: %s 缺少 %q", name, path, want)
			}
		}
		for _, m := range platformDocLink.FindAllStringSubmatch(body, -1) {
			if !reachable[m[1]] {
				t.Errorf("%s: %s 里的互链 /docs/platforms/%s.html 指向未注册的插件（DocsHandler 会返回 404）", name, path, m[1])
			}
		}
	}
}

// TestPluginDocsReachableThroughRegistry 走一遍真实链路：插件实例 → WebUI() → docs.html。
// 目录扫描看不出 //go:embed 与 fs.Sub 的根路径不一致，这条能——它是 DocsHandler
// 注入 resolver 后唯一依赖的那条路。
func TestPluginDocsReachableThroughRegistry(t *testing.T) {
	reg := registry.New()
	if err := RegisterAll(reg, nil); err != nil {
		t.Fatalf("注册 Provider 失败: %v", err)
	}
	for _, name := range []string{
		"qq", "telegram", "dingtalk", "feishu_bot", "discord", "slack", "email_smtp",
	} {
		p, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s 未注册", name)
		}
		data, ok := contract.PluginDocs(p)
		if !ok {
			t.Errorf("%s: 通过 WebUI() 读不到 docs.html", name)
			continue
		}
		if !strings.Contains(string(data), `class="doc-main"`) {
			t.Errorf("%s: docs.html 内容异常（缺 main.doc-main）", name)
		}
	}
}
