// Command gen-providers 扫描 internal/provider/ 下的插件目录，生成 register_gen.go。
//
// 约定（新增 Provider 只需满足这四条）：
//  1. 目录位于 internal/provider/<name>/，name 与包名一致；
//  2. 目录内必须有 meta.json，且其 name 字段等于目录名；
//  3. 包内提供 func New(env *contract.Env) contract.Provider；
//  4. 目录内至少有一个非测试的 .go 文件。
//
// meta.json 的 generate 字段为 false 时，该插件不会被写入 register_gen.go，
// 即「编译期停用」：代码保留、通道数据保留，改回 true 重新生成即可恢复。
//
// 生成器不引入第三方依赖，只做静态语法、字段与目录名一致性检查，
// 最终由 go build 兜底类型检查。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 基础设施目录不视为 Provider。
var reservedDirs = map[string]bool{
	"contract": true,
	"registry": true,
	"gen":      true,
	"webui":    true,
	"internal": true,
	"testdata": true,
}

const (
	outputName = "register_gen.go"
	metaName   = "meta.json"
)

type plugin struct {
	DirName     string // 目录名
	PkgName     string // 包名
	Import      string // 完整 import 路径
	DisplayName string // 仅用于跳过提示
	ChannelType string // channels.type 落库值，缺省等于 DirName
	Disabled    bool   // meta.json 里 generate=false
}

// metaFile 是生成器关心的 meta.json 子集；完整字段定义在 contract.Meta。
// 这里单独定义而不 import contract，是为了让生成器保持「只读文件不依赖运行时」。
type metaFile struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	ChannelType string `json:"channel_type"`
	Generate    *bool  `json:"generate"`
}

// pluginNameRe 与 contract.ValidPluginName 同一条规则：
// 插件标识与通道类型都要求小写开头、只含 [a-z0-9_-]、最长 32。
var pluginNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func main() {
	root := flag.String("root", "", "仓库根目录（默认从当前目录向上查找 go.mod）")
	flag.Parse()
	if err := run(*root); err != nil {
		fmt.Fprintln(os.Stderr, "gen-providers:", err)
		os.Exit(1)
	}
}

func run(root string) error {
	dir, err := providerDir(root)
	if err != nil {
		return err
	}
	modRoot, modPath, err := moduleOf(dir)
	if err != nil {
		return err
	}
	plugins, err := scan(dir)
	if err != nil {
		return err
	}
	all := make([]plugin, 0, len(plugins))
	enabled := make([]string, 0, len(plugins))
	skipped := make([]string, 0, len(plugins))
	byType := make(map[string]string, len(plugins))
	for _, p := range plugins {
		rel, err := filepath.Rel(modRoot, filepath.Join(dir, p.DirName))
		if err != nil {
			return err
		}
		p.Import = modPath + "/" + filepath.ToSlash(rel)
		all = append(all, p)
		if p.Disabled {
			skipped = append(skipped, fmt.Sprintf("%s（%s）", p.DirName, p.DisplayName))
			continue
		}
		// 唯一性必须在生成期拦下：adapter.Registry.Register 以 channel_type 为键，
		// 撞车是静默覆盖 —— 表现为线上某类通道随机被另一个插件接管。
		if prev, ok := byType[p.ChannelType]; ok {
			return fmt.Errorf("channel_type 冲突：%s 与 %s 都声明为 %q（每个通道类型的发送器必须唯一）",
				prev, p.DirName, p.ChannelType)
		}
		byType[p.ChannelType] = p.DirName
		enabled = append(enabled, p.DirName)
	}

	src, err := render(all)
	if err != nil {
		return err
	}
	out := filepath.Join(dir, outputName)
	if err := os.WriteFile(out, src, 0o644); err != nil {
		return err
	}
	fmt.Printf("gen-providers: 已生成 %s（%d 个 Provider: %s）\n", out, len(enabled), strings.Join(enabled, ", "))
	if len(byType) > 0 {
		types := make([]string, 0, len(byType))
		for ct, name := range byType {
			types = append(types, name+"="+ct)
		}
		sort.Strings(types)
		fmt.Printf("gen-providers: channel_type: %s\n", strings.Join(types, ", "))
	}
	if len(skipped) > 0 {
		fmt.Printf("gen-providers: 按 meta.json 的 generate=false 跳过 %d 个: %s\n", len(skipped), strings.Join(skipped, ", "))
	}
	return nil
}

// providerDir 定位 internal/provider 目录：优先用 -root，其次当前目录，
// 再次从当前目录向上查找（支持在仓库根执行 go generate）。
func providerDir(root string) (string, error) {
	if root != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			return "", err
		}
		dir := filepath.Join(abs, "internal", "provider")
		if isDir(dir) {
			return dir, nil
		}
		if isDir(abs) && filepath.Base(abs) == "provider" {
			return abs, nil
		}
		return "", fmt.Errorf("%s 下找不到 internal/provider", abs)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if isDir(cwd) && hasGoModAbove(cwd) {
		if filepath.Base(cwd) == "provider" || hasGoFile(cwd) || isDir(filepath.Join(cwd, "contract")) {
			return cwd, nil
		}
	}
	// 在仓库根执行：找 internal/provider
	for d := cwd; ; d = filepath.Dir(d) {
		if isDir(filepath.Join(d, "internal", "provider")) && fileExists(filepath.Join(d, "go.mod")) {
			return filepath.Join(d, "internal", "provider"), nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
	}
	return "", fmt.Errorf("找不到 internal/provider（当前目录 %s）", cwd)
}

func moduleOf(dir string) (root string, modPath string, err error) {
	for d := dir; ; d = filepath.Dir(d) {
		gomod := filepath.Join(d, "go.mod")
		if fileExists(gomod) {
			raw, rerr := os.ReadFile(gomod)
			if rerr != nil {
				return "", "", rerr
			}
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "module ") {
					return d, strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
				}
			}
			return "", "", fmt.Errorf("%s 缺少 module 行", gomod)
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
	}
	return "", "", fmt.Errorf("%s 之上找不到 go.mod", dir)
}

// scan 识别符合约定的插件目录，返回按目录名稳定排序的结果。
func scan(dir string) ([]plugin, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []plugin
	seen := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || reservedDirs[name] {
			continue
		}
		files, err := goFiles(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			continue // 纯资源目录（如只有 webui/），不作为插件
		}
		pkg, err := checkPackage(filepath.Join(dir, name), files)
		if err != nil {
			return nil, err
		}
		if pkg != name {
			return nil, fmt.Errorf("%s: 包名 %q 必须与目录名 %q 一致", filepath.Join(dir, name), pkg, name)
		}
		meta, err := readMeta(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if meta.Name != name {
			return nil, fmt.Errorf("%s: name 字段为 %q，与目录名 %q 不一致", filepath.Join(dir, name, metaName), meta.Name, name)
		}
		if prev, ok := seen[pkg]; ok {
			return nil, fmt.Errorf("插件名称重复：%s 与 %s 的包名都是 %q", prev, name, pkg)
		}
		seen[pkg] = name
		display := meta.DisplayName
		if display == "" {
			display = name
		}
		// channel_type 缺省复用插件名：复制模板改名后不必再同步一处常量。
		ct := strings.TrimSpace(meta.ChannelType)
		if ct == "" {
			ct = name
		}
		if !pluginNameRe.MatchString(ct) {
			return nil, fmt.Errorf("%s: channel_type %q 不合法（需匹配 ^[a-z][a-z0-9_-]{0,31}$）", filepath.Join(dir, name, metaName), ct)
		}
		out = append(out, plugin{
			DirName:     name,
			PkgName:     pkg,
			DisplayName: display,
			ChannelType: ct,
			Disabled:    meta.Generate != nil && !*meta.Generate,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DirName < out[j].DirName })
	return out, nil
}

func goFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	sort.Strings(out)
	return out, nil
}

// checkPackage 校验包名与统一构造函数。
func checkPackage(dir string, files []string) (string, error) {
	fset := token.NewFileSet()
	var pkgName string
	found := false
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			return "", fmt.Errorf("%s: %w", f, err)
		}
		if pkgName == "" {
			pkgName = file.Name.Name
		} else if pkgName != file.Name.Name {
			return "", fmt.Errorf("%s: 同一目录存在多个包名（%s / %s）", dir, pkgName, file.Name.Name)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != "New" {
				continue
			}
			if err := checkCtor(fset, fn); err != nil {
				return "", fmt.Errorf("%s: %w", filepath.Join(dir, filepath.Base(fset.Position(fn.Pos()).Filename)), err)
			}
			found = true
		}
	}
	if !found {
		return "", fmt.Errorf("%s: 缺少统一构造函数 func New(env *contract.Env) contract.Provider", dir)
	}
	if reservedDirs[pkgName] {
		return "", fmt.Errorf("%s: 包名 %q 属于基础设施保留名", dir, pkgName)
	}
	return pkgName, nil
}

func checkCtor(fset *token.FileSet, fn *ast.FuncDecl) error {
	n := 0
	for _, f := range fn.Type.Params.List {
		if len(f.Names) == 0 {
			n++
			continue
		}
		n += len(f.Names)
	}
	if n != 1 {
		return fmt.Errorf("func New 必须且只能有一个参数 *contract.Env（当前 %d 个）", n)
	}
	typ := string(exprText(fset, fn.Type.Params.List[0].Type))
	if typ != "*contract.Env" {
		return fmt.Errorf("func New 的参数类型必须是 *contract.Env（当前 %s）", typ)
	}
	return nil
}

// exprText 粗略还原类型表达式文本，仅用于错误提示与参数校验。
func exprText(fset *token.FileSet, e ast.Expr) []byte {
	start := fset.Position(e.Pos()).Offset
	end := fset.Position(e.End()).Offset
	if start < 0 || end < start {
		return nil
	}
	f := fset.File(e.Pos())
	if f == nil {
		return nil
	}
	raw, err := os.ReadFile(f.Name())
	if err != nil || end > len(raw) {
		return nil
	}
	return bytes.TrimSpace(raw[start:end])
}

// readMeta 读取并校验插件目录下的 meta.json。
func readMeta(dir string) (metaFile, error) {
	p := filepath.Join(dir, metaName)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return metaFile{}, fmt.Errorf("%s: 缺少 %s（插件身份与是否被收录都由它决定，见 docs/provider-plugin.md）", dir, metaName)
		}
		return metaFile{}, err
	}
	var m metaFile
	if err := json.Unmarshal(raw, &m); err != nil {
		return metaFile{}, fmt.Errorf("%s: %w", p, err)
	}
	if strings.TrimSpace(m.Name) == "" {
		return metaFile{}, fmt.Errorf("%s: 缺少 name 字段", p)
	}
	return m, nil
}

func render(plugins []plugin) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by gen-providers. DO NOT EDIT.\n")
	b.WriteString("// 由 internal/provider/gen 扫描 internal/provider/* 生成；新增 Provider 后请执行 go generate ./internal/provider/...\n")
	b.WriteString("// 收录与否由各插件的 meta.json 决定：generate=false 的插件不会出现在下面的注册列表里。\n\n")
	b.WriteString("package provider\n\n")
	b.WriteString("import (\n")
	b.WriteString("\t\"notifyhub/internal/provider/contract\"\n")
	for _, p := range plugins {
		if p.Disabled {
			continue
		}
		fmt.Fprintf(&b, "\t%q\n", p.Import)
	}
	b.WriteString("\t\"notifyhub/internal/provider/registry\"\n")
	b.WriteString(")\n\n")
	b.WriteString("// RegisterAll 按目录名顺序注册全部 Provider；env 由主程序注入。\n")
	b.WriteString("func RegisterAll(reg *registry.Registry, env *contract.Env) error {\n")
	b.WriteString("\tall := []contract.Provider{\n")
	for _, p := range plugins {
		if p.Disabled {
			continue
		}
		fmt.Fprintf(&b, "\t\t%s.New(env),\n", p.PkgName)
	}
	b.WriteString("\t}\n")
	b.WriteString("\tfor _, p := range all {\n")
	b.WriteString("\t\tif err := reg.Register(p); err != nil {\n")
	b.WriteString("\t\t\treturn err\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn nil\n")
	b.WriteString("}\n")

	// 把被跳过的插件写进注释：否则「这个插件明明在仓库里却查不到」会很难排查。
	var disabled []plugin
	for _, p := range plugins {
		if p.Disabled {
			disabled = append(disabled, p)
		}
	}
	if len(disabled) > 0 {
		b.WriteString("\n// 以下插件在 meta.json 中标记 generate=false，未注册：\n")
		for _, p := range disabled {
			fmt.Fprintf(&b, "//   %s\t%s\n", p.DirName, p.DisplayName)
		}
	}

	// 未使用的 import 会导致编译失败（例如 0 个插件时 contract/registry 仍被用到）。
	src, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("生成代码无法通过 gofmt: %w\n%s", err, b.String())
	}
	return src, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func hasGoModAbove(dir string) bool {
	for d := dir; ; d = filepath.Dir(d) {
		if fileExists(filepath.Join(d, "go.mod")) {
			return true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false
		}
	}
}

func hasGoFile(dir string) bool {
	files, err := goFiles(dir)
	return err == nil && len(files) > 0
}
