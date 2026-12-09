package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"notifyhub/internal/adapter"
	"notifyhub/internal/admin"
	"notifyhub/internal/api"
	"notifyhub/internal/config"
	"notifyhub/internal/engine"
	"notifyhub/internal/logx"
	"notifyhub/internal/model"
	"notifyhub/internal/probe"
	"notifyhub/internal/provider"
	"notifyhub/internal/provider/contract"
	"notifyhub/internal/provider/registry"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
	"notifyhub/internal/webui"
)

func main() {
	args := os.Args[1:]
	// 顶层短选项必须在 runServe 之前拦截，否则会被当成 serve 的 flag 解析。
	if len(args) == 1 {
		switch args[0] {
		case "version", "-v", "--version":
			fmt.Println(api.Version)
			return
		case "help", "-h", "--help":
			usage()
			return
		}
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		runServe(args)
		return
	}
	switch args[0] {
	case "serve":
		runServe(args[1:])
	case "channel":
		cmdChannel(args[1:])
	case "group":
		cmdGroup(args[1:])
	case "fallback":
		cmdFallback(args[1:])
	case "token":
		cmdToken(args[1:])
	case "settings":
		cmdSettings(args[1:])
	case "reset-password":
		cmdResetPassword(args[1:])
	case "send":
		cmdSend(args[1:])
	case "version", "-v", "--version":
		fmt.Println(api.Version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", args[0])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`notify-hub - 统一 Webhook 通知网关

用法:
  notify-hub [serve] [-listen addr]        启动 HTTP 服务（默认）
  notify-hub channel add|list|enable|disable|rm|show|test
  notify-hub group add|list|add-channel|rm-channel|rm
  notify-hub fallback set|unset|show
  notify-hub token info|reset
  notify-hub settings list|get|set
  notify-hub reset-password            重置 WebUI 管理员密码（忘记密码时用）
  notify-hub send -target NAME -content TEXT

环境变量: NH_LISTEN / NH_DATA_DIR / NH_MASTER_KEY / NH_TRUST_PROXY
`)
}

// ---------- bootstrap ----------

type app struct {
	cfg     config.Config
	st      *store.Store
	kr      *secret.Keyring
	log     *slog.Logger
	reg     *registry.Registry // Provider 注册中心
	senders *adapter.Registry  // 发送能力（引擎唯一依赖）
	env     *contract.Env      // 注入给 Provider 的公共依赖
	eng     *engine.Engine
	http    *http.Client
	// initOnce 保证 Provider.Init 只执行一次：serve 路径在 AdminKit 注入后调用，
	// CLI 路径在 boot 内调用，两条路径不会重复初始化。
	initOnce sync.Once
}

var netDialer = &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           netDialer.DialContext,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   3 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Transport: tr}
}

func boot(withEngine bool) *app {
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		fatal("创建数据目录失败", err)
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		fatal("打开数据库失败", err)
	}
	if err := st.Migrate(cfg.DBPath()); err != nil {
		fatal("数据库迁移失败", err)
	}
	ctx := context.Background()
	if err := st.EnsureDefaults(ctx); err != nil {
		fatal("初始化默认配置失败", err)
	}
	// NH_TRUST_PROXY 显式设置时作为一次性种子写入设置表（此后以 WebUI 为准）。
	if v, ok := os.LookupEnv("NH_TRUST_PROXY"); ok && v != "" {
		if raw, err := st.LoadSettingsRaw(ctx); err == nil && raw["trust_proxy"] != v {
			if err := st.SaveSettings(ctx, map[string]string{"trust_proxy": v}); err != nil {
				fatal("写入 trust_proxy 失败", err)
			}
		}
	}
	kr, err := secret.Load(cfg.DataDir, cfg.MasterKey)
	if err != nil {
		fatal("加载主密钥失败", err)
	}
	a := &app{cfg: cfg, st: st, kr: kr, http: newHTTPClient()}
	a.env = &contract.Env{
		Store:   st,
		Keyring: kr,
		HTTP:    a.http,
		Log:     logx.New("info"),
		DataDir: cfg.DataDir,
		Version: api.Version,
	}
	a.reg = registry.New()
	if err := provider.RegisterAll(a.reg, a.env); err != nil {
		fatal("注册 Provider 失败", err)
	}
	a.senders = buildSenders(a.reg)
	if withEngine {
		eng, err := engine.New(st, kr, logx.New("info"), a.senders, a.http)
		if err != nil {
			fatal("加载配置快照失败", err)
		}
		a.eng = eng
	} else {
		// CLI 子命令不创建管理端，AdminKit 保持零值；initProviders 因此延迟到
		// serve 路径注入 Admin 后再执行，避免插件在 Init 里拿到空 Admin。
		a.initProviders(context.Background())
	}
	return a
}

// buildSenders 把实现了 SenderProvider 的插件汇总成引擎使用的发送注册表。
func buildSenders(reg *registry.Registry) *adapter.Registry {
	out := adapter.NewRegistry()
	for _, p := range reg.All() {
		sp, ok := p.(contract.SenderProvider)
		if !ok || sp.Sender() == nil {
			continue
		}
		out.Register(sp.Sender())
	}
	return out
}

func (a *app) initProviders(ctx context.Context) {
	a.initOnce.Do(func() {
		for _, p := range a.reg.All() {
			// serve 路径（a.eng != nil）必须先注入 AdminKit 再 Init；
			// 顺序被改错时在启动期报错，而不是等管理请求进来才 nil panic。
			if a.eng != nil && !a.env.Admin.Ready() {
				if _, ok := p.(contract.AdminProvider); ok {
					fatal("Provider "+p.Name()+" 需要 AdminKit，但 Init 早于注入执行", nil)
				}
			}
			if err := p.Init(ctx); err != nil {
				fatal("初始化 Provider "+p.Name()+" 失败", err)
			}
		}
	})
}

func (a *app) closeProviders() {
	for _, p := range a.reg.All() {
		if err := p.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "关闭 Provider %s 失败: %v\n", p.Name(), err)
		}
	}
}

func (a *app) ensureToken() (created bool, plain string) {
	ctx := context.Background()
	hash, err := a.st.GetSetting(ctx, "call_token_hash")
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fatal("读取 Token 失败", err)
	}
	if hash != "" {
		return false, ""
	}
	token, err := newToken()
	if err != nil {
		fatal("生成 Token 失败", err)
	}
	if err := a.st.SaveSettings(ctx, map[string]string{
		"call_token_hash": sha256Hex(token),
		"call_token_enc":  a.encToken(token),
	}); err != nil {
		fatal("写入 Token 失败", err)
	}
	path := filepath.Join(a.cfg.DataDir, "initial_token.txt")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		fatal("写入 initial_token.txt 失败", err)
	}
	return true, token
}

// encToken 加密 Token 明文供 WebUI 二次查看；失败时返回空串（不影响鉴权，仅不可回看）。
func (a *app) encToken(token string) string {
	blob, err := a.kr.Encrypt([]byte(token))
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(blob)
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "nh_" + base64.RawURLEncoding.EncodeToString(b), nil
}

// ---------- serve ----------

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "", "监听地址，覆盖 NH_LISTEN")
	fs.Parse(args)

	initTimezone()

	cfg := config.Load()
	if *listen != "" {
		cfg.Listen = *listen
	}
	a := boot(true)
	a.cfg = cfg

	created, token := a.ensureToken()
	if created {
		fmt.Println("========================================")
		fmt.Println("首次启动：调用 Token 已生成")
		fmt.Println("  " + token)
		fmt.Println("已写入 " + filepath.Join(cfg.DataDir, "initial_token.txt") + "（权限 600）")
		fmt.Println("========================================")
	} else {
		fmt.Println("Token 已存在，可在 WebUI「调用 Token」页查看或重置；备份见 " + filepath.Join(cfg.DataDir, "initial_token.txt"))
	}

	logger := logx.New("info")
	probeRunner := probe.New(a.eng, a.st, logger)
	adminSrv := admin.New(a.st, a.eng, a.kr, logger, probeRunner, a.reg,
		cfg.DataDir, api.Version, cfg.TrustProxy)
	// 插件继承统一的认证与审计能力；AdminKit 必须先注入再执行 Init。
	a.env.Admin = adminSrv.Kit()
	a.initProviders(context.Background())
	if err := adminSrv.MountProviders(); err != nil {
		fatal("挂载 Provider 管理路由失败", err)
	}

	// 首次使用 WebUI 需要一次性 Setup Token（BR-10-02）。
	bootCtx := context.Background()
	if setupToken, err := adminSrv.EnsureSetupToken(bootCtx); err != nil {
		fmt.Fprintf(os.Stderr, "提示: 生成 WebUI 初始化令牌失败: %v\n", err)
	} else if setupToken != "" {
		fmt.Println("----------------------------------------")
		fmt.Println("WebUI 尚未初始化，请打开根路径完成创建管理员密码")
		fmt.Println("  一次性初始化令牌: " + setupToken)
		fmt.Println("  已写入 " + filepath.Join(cfg.DataDir, "setup_token.txt") + "（权限 600）")
		fmt.Println("----------------------------------------")
	}

	apiSrv := api.New(a.eng, a.st, logger, cfg.TrustProxy)
	mux := http.NewServeMux()
	mux.Handle("/admin/api/", adminSrv.Handler())
	// 各 Provider 的独立管理页面（资源来自插件内嵌的 webui/）。
	// 静态页面不能靠前端跳登录挡人，统一走服务端会话校验。
	mux.Handle(admin.ProviderUIPrefix, adminSrv.PageGuard(adminSrv.ProviderUIHandler()))
	// 内嵌文档站同样是纯静态页面，未登录直接重定向回控制台登录页。
	// 平台文档随插件走（<插件>/webui/docs.html），这里注入 resolver 取内容；
	// 对外 URL 仍是 /docs/platforms/<name>.html，站点导航与站内互链无需感知。
	mux.Handle(webui.DocsPrefix, adminSrv.PageGuard(webui.DocsHandler(func(name string) ([]byte, bool) {
		p, ok := a.reg.Get(name)
		if !ok {
			return nil, false
		}
		return contract.PluginDocs(p)
	})))
	// 对外 JSON API 独占 /api/ 命名空间（含其自身的 JSON 404）。
	mux.Handle("/api/", apiSrv.Handler())
	mux.Handle("/healthz", apiSrv.Handler())
	mux.Handle("/readyz", apiSrv.Handler())
	// 其余全部是 SPA（/、/setup、/channels 等客户端路由）。
	mux.Handle("/", webui.Handler())

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       35 * time.Second,
		WriteTimeout:      40 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a.eng.StartReloadLoop(ctx, 2*time.Second)
	probeRunner.Start(ctx)
	go a.eng.RecoverPending(ctx)
	go a.cleanupLoop(ctx)

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Printf("notify-hub %s 监听 %s，数据目录 %s\n", api.Version, cfg.Listen, cfg.DataDir)
	fmt.Printf("  WebUI : http://%s/\n", displayAddr(cfg.Listen))
	fmt.Printf("  API   : http://%s/api/v1/notify\n", displayAddr(cfg.Listen))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal("HTTP 服务异常退出", err)
	}
	a.closeProviders()
	a.st.Close()
	fmt.Println("已停止")
}

// displayAddr 把 0.0.0.0:8080 之类换成可点击的 localhost 形式。
func displayAddr(addr string) string {
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}

// initTimezone 允许用 NH_TZ 指定业务时区（兜底自检与日志清理都按本地时间算）。
func initTimezone() {
	name := os.Getenv("NH_TZ")
	if name == "" {
		name = os.Getenv("TZ")
	}
	if name == "" {
		return
	}
	if loc, err := time.LoadLocation(name); err == nil {
		time.Local = loc
	}
}

// cleanupLoop 每天 03:00（本地时区）清理过期投递记录。
func (a *app) cleanupLoop(ctx context.Context) {
	for {
		wait := nextAt(3, 0)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		raw, err := a.st.LoadSettingsRaw(ctx)
		if err != nil {
			continue
		}
		s := model.ParseSettings(raw)
		n, err := a.st.Cleanup(ctx, s.RetentionDays)
		if err != nil {
			fmt.Fprintf(os.Stderr, "清理过期日志失败: %v\n", err)
			continue
		}
		_, _ = a.st.CleanupSessions(ctx)
		if n > 0 {
			fmt.Printf("已清理过期投递记录 %d 条\n", n)
		}
	}
}

// nextAt 返回距离下一个 hour:min 的时长（跳过已过的今天）。
func nextAt(hour, min int) time.Duration {
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return time.Until(next)
}

// ---------- channel ----------

func cmdChannel(args []string) {
	if len(args) == 0 {
		fmt.Println("用法: notify-hub channel add|list|enable|disable|rm|show|test")
		return
	}
	a := boot(false)
	ctx := context.Background()
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("channel add", flag.ExitOnError)
		name := fs.String("name", "", "通道名（1-64 字符，与组名共命名空间）")
		typ := fs.String("type", "", "通道类型（默认取已注册的唯一类型）")
		appID := fs.String("app-id", "", "QQ 机器人 AppID")
		appSecret := fs.String("app-secret", "", "QQ 机器人 AppSecret")
		targetType := fs.String("target-type", "group", "QQ 目标类型 group|c2c")
		targetID := fs.String("target-id", "", "群 openid 或用户 openid")
		disabled := fs.Bool("disabled", false, "创建后先禁用")
		timeoutMS := fs.Int("timeout-ms", 0, "覆盖单通道超时（毫秒）")
		cfgKV := fs.String("config", "", "通用参数，逗号分隔 k=v")
		fs.Parse(args[1:])

		if *name == "" {
			fatal("必须提供 -name", nil)
		}
		if *typ == "" {
			types := a.senders.Types()
			switch len(types) {
			case 0:
				fatal("没有已注册的通道类型", nil)
			case 1:
				*typ = types[0]
			default:
				fatal("请用 -type 指定通道类型（可用: "+strings.Join(types, ", ")+"）", nil)
			}
		}
		cfg := map[string]string{}
		for _, kv := range strings.Split(*cfgKV, ",") {
			kv = strings.TrimSpace(kv)
			if kv == "" {
				continue
			}
			parts := strings.SplitN(kv, "=", 2)
			if len(parts) == 2 {
				cfg[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
			}
		}
		// 便捷参数直接映射成配置键；具体键名由各 Provider 自己解释。
		if *appID != "" {
			cfg["app_id"] = *appID
		}
		if *appSecret != "" {
			cfg["app_secret"] = *appSecret
		}
		if *targetType != "" {
			cfg["target_type"] = *targetType
		}
		if *targetID != "" {
			cfg["target_id"] = *targetID
		}
		sender, ok := a.senders.Get(*typ)
		if !ok {
			fatal("未知通道类型: "+*typ+"（可用: "+strings.Join(a.senders.Types(), ", ")+"）", nil)
		}
		if err := sender.Validate(cfg); err != nil {
			fatal("参数校验失败: "+err.Error(), nil)
		}
		enc, err := a.kr.Encrypt(mustJSON(cfg))
		if err != nil {
			fatal("加密通道配置失败", err)
		}
		id, err := a.st.CreateChannel(ctx, store.ChannelInput{
			Name: *name, Type: *typ, ConfigEnc: enc, Enabled: !*disabled, TimeoutMS: *timeoutMS,
		})
		if errors.Is(err, store.ErrNameTaken) {
			fatal("名称 "+*name+" 已被其他通道或分组占用", nil)
		}
		if err != nil {
			fatal("创建通道失败", err)
		}
		_ = a.st.InsertAudit(ctx, store.AuditEntry{Actor: "api", Action: "create", ObjectType: "channel", ObjectID: id,
			AfterJSON: string(mustJSON(store.MaskConfig(cfg)))})
		fmt.Printf("已创建通道 %s (id=%s, type=%s)\n", *name, id, *typ)

	case "list":
		list, err := a.st.ListChannels(ctx)
		if err != nil {
			fatal("读取通道失败", err)
		}
		if len(list) == 0 {
			fmt.Println("（无通道，用 channel add 创建）")
			return
		}
		fmt.Printf("%-24s %-14s %-8s %-8s %-20s\n", "NAME", "TYPE", "ENABLED", "STATUS", "TARGET")
		for _, c := range list {
			cfg := a.decrypt(c)
			fmt.Printf("%-24s %-14s %-8v %-8s %-20s\n", c.Name, c.Type, c.Enabled, c.Status, cfg["target_id"])
		}

	case "show":
		if len(args) < 2 {
			fatal("用法: channel show NAME", nil)
		}
		c, err := a.st.GetChannelByName(ctx, args[1])
		if err != nil {
			fatal("通道不存在", err)
		}
		cfg := a.decrypt(c)
		out := store.MaskConfig(cfg)
		fmt.Printf("name=%s type=%s enabled=%v status=%s timeout_ms=%d\n", c.Name, c.Type, c.Enabled, c.Status, c.TimeoutMS)
		for _, k := range sortedKeys(out) {
			fmt.Printf("  %s = %s\n", k, out[k])
		}

	case "enable", "disable":
		if len(args) < 2 {
			fatal("用法: channel "+args[0]+" NAME", nil)
		}
		c, err := a.st.GetChannelByName(ctx, args[1])
		if err != nil {
			fatal("通道不存在", err)
		}
		if err := a.st.SetChannelEnabled(ctx, c.ID, args[0] == "enable"); err != nil {
			fatal("更新通道状态失败", err)
		}
		fmt.Printf("通道 %s 已%s\n", c.Name, map[bool]string{true: "启用", false: "禁用"}[args[0] == "enable"])

	case "rm":
		if len(args) < 2 {
			fatal("用法: channel rm NAME", nil)
		}
		c, err := a.st.GetChannelByName(ctx, args[1])
		if err != nil {
			fatal("通道不存在", err)
		}
		if err := a.st.DeleteChannel(ctx, c.ID); err != nil {
			fatal("删除通道失败", err)
		}
		_ = a.st.InsertAudit(ctx, store.AuditEntry{Actor: "api", Action: "delete", ObjectType: "channel", ObjectID: c.ID})
		fmt.Printf("通道 %s 已软删除，名字已释放\n", c.Name)

	case "test":
		fs := flag.NewFlagSet("channel test", flag.ExitOnError)
		content := fs.String("content", "", "测试内容（留空则自动带通道名与时间）")
		fs.Parse(args[1:])
		if fs.NArg() < 1 {
			fatal("用法: channel test NAME [-content TEXT]", nil)
		}
		name := fs.Arg(0)
		text := strings.TrimSpace(*content)
		if text == "" {
			// 与 WebUI 测试按钮同一格式：群里同时挂多台机器人时，靠内容就能认出是哪条通道。
			text = fmt.Sprintf("notify-hub 测试消息 · 通道「%s」 · %s", name, time.Now().Format("2006-01-02 15:04:05"))
		}
		doSend(a, name, "", text, "", "low")

	default:
		fmt.Println("未知子命令:", args[0])
	}
}

func (a *app) decrypt(c model.Channel) map[string]string {
	cfg := map[string]string{}
	if len(c.ConfigEnc) == 0 {
		return cfg
	}
	plain, err := a.kr.Decrypt(c.ConfigEnc)
	if err != nil {
		fatal("通道 "+c.Name+" 配置解密失败（主密钥不匹配？）", err)
	}
	if err := json.Unmarshal(plain, &cfg); err != nil {
		fatal("通道 "+c.Name+" 配置解析失败", err)
	}
	return cfg
}

// ---------- group ----------

func cmdGroup(args []string) {
	if len(args) == 0 {
		fmt.Println("用法: notify-hub group add|list|add-channel|rm-channel|rm")
		return
	}
	a := boot(false)
	ctx := context.Background()
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("group add", flag.ExitOnError)
		name := fs.String("name", "", "组名")
		desc := fs.String("desc", "", "备注")
		fs.Parse(args[1:])
		if *name == "" {
			fatal("必须提供 -name", nil)
		}
		id, err := a.st.CreateGroup(ctx, *name, *desc)
		if errors.Is(err, store.ErrNameTaken) {
			fatal("名称 "+*name+" 已被其他通道或分组占用", nil)
		}
		if err != nil {
			fatal("创建分组失败", err)
		}
		_ = a.st.InsertAudit(ctx, store.AuditEntry{Actor: "api", Action: "create", ObjectType: "group", ObjectID: id})
		fmt.Printf("已创建分组 %s (id=%s)\n", *name, id)

	case "list":
		groups, err := a.st.ListGroups(ctx)
		if err != nil {
			fatal("读取分组失败", err)
		}
		chans, _ := a.st.ListChannels(ctx)
		byID := map[string]string{}
		for _, c := range chans {
			byID[c.ID] = c.Name
		}
		if len(groups) == 0 {
			fmt.Println("（无分组，用 group add 创建）")
			return
		}
		for _, g := range groups {
			names := make([]string, 0, len(g.MemberIDs))
			for _, id := range g.MemberIDs {
				if n, ok := byID[id]; ok {
					names = append(names, n)
				}
			}
			fmt.Printf("%s (%d) : %s\n", g.Name, len(g.MemberIDs), strings.Join(names, ", "))
		}

	case "add-channel":
		fs := flag.NewFlagSet("group add-channel", flag.ExitOnError)
		gname := fs.String("group", "", "组名")
		cname := fs.String("channel", "", "通道名")
		fs.Parse(args[1:])
		g, err := a.findGroup(ctx, *gname)
		if err != nil {
			fatal("分组不存在: "+*gname, err)
		}
		c, err := a.st.GetChannelByName(ctx, *cname)
		if err != nil {
			fatal("通道不存在: "+*cname, err)
		}
		if err := a.st.AddGroupMember(ctx, g.ID, c.ID); err != nil {
			fatal("加入分组失败", err)
		}
		fmt.Printf("%s 已加入分组 %s\n", c.Name, g.Name)

	case "rm-channel":
		fs := flag.NewFlagSet("group rm-channel", flag.ExitOnError)
		gname := fs.String("group", "", "组名")
		cname := fs.String("channel", "", "通道名")
		fs.Parse(args[1:])
		g, err := a.findGroup(ctx, *gname)
		if err != nil {
			fatal("分组不存在: "+*gname, err)
		}
		c, err := a.st.GetChannelByName(ctx, *cname)
		if err != nil {
			fatal("通道不存在: "+*cname, err)
		}
		if err := a.st.RemoveGroupMember(ctx, g.ID, c.ID); err != nil {
			fatal("移出分组失败", err)
		}
		fmt.Printf("%s 已移出分组 %s\n", c.Name, g.Name)

	case "rm":
		if len(args) < 2 {
			fatal("用法: group rm NAME", nil)
		}
		g, err := a.findGroup(ctx, args[1])
		if err != nil {
			fatal("分组不存在", err)
		}
		if err := a.st.DeleteGroup(ctx, g.ID); err != nil {
			fatal("删除分组失败", err)
		}
		fmt.Printf("分组 %s 已删除（成员通道保留）\n", g.Name)

	default:
		fmt.Println("未知子命令:", args[0])
	}
}

func (a *app) findGroup(ctx context.Context, name string) (model.Group, error) {
	groups, err := a.st.ListGroups(ctx)
	if err != nil {
		return model.Group{}, err
	}
	for _, g := range groups {
		if strings.EqualFold(g.Name, name) {
			return g, nil
		}
	}
	return model.Group{}, store.ErrNotFound
}

// ---------- fallback ----------

func cmdFallback(args []string) {
	if len(args) == 0 {
		fmt.Println("用法: notify-hub fallback set NAME | unset | show")
		return
	}
	a := boot(false)
	ctx := context.Background()
	switch args[0] {
	case "set":
		if len(args) < 2 {
			fatal("用法: fallback set NAME", nil)
		}
		c, err := a.st.GetChannelByName(ctx, args[1])
		if err != nil {
			fatal("通道不存在", err)
		}
		if err := a.st.SetSetting(ctx, "fallback_channel_id", c.ID); err != nil {
			fatal("设置兜底通道失败", err)
		}
		_ = a.st.InsertAudit(ctx, store.AuditEntry{Actor: "api", Action: "update", ObjectType: "setting",
			ObjectID: "fallback_channel_id", AfterJSON: c.Name})
		fmt.Printf("兜底通道已设为 %s\n", c.Name)
	case "unset":
		if err := a.st.SetSetting(ctx, "fallback_channel_id", ""); err != nil {
			fatal("清除兜底通道失败", err)
		}
		fmt.Println("兜底通道已清除")
	case "show":
		raw, err := a.st.LoadSettingsRaw(ctx)
		if err != nil {
			fatal("读取设置失败", err)
		}
		id := raw["fallback_channel_id"]
		if id == "" {
			fmt.Println("未设置兜底通道")
			return
		}
		c, err := a.st.GetChannel(ctx, id)
		if err != nil {
			fmt.Printf("兜底通道 id=%s 已不存在\n", id)
			return
		}
		fmt.Printf("兜底通道: %s (type=%s, enabled=%v)\n", c.Name, c.Type, c.Enabled)
	default:
		fmt.Println("未知子命令:", args[0])
	}
}

// ---------- token ----------

func cmdToken(args []string) {
	a := boot(false)
	ctx := context.Background()
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "", "info":
		raw, err := a.st.LoadSettingsRaw(ctx)
		if err != nil {
			fatal("读取设置失败", err)
		}
		if raw["call_token_hash"] == "" {
			fmt.Println("尚未生成调用 Token（启动 serve 会自动生成）")
			return
		}
		printKV(raw, []string{"token_last_used_at", "token_last_used_ip", "token_call_count"})
		fmt.Println("明文可在 WebUI「调用 Token」页查看（登录后点眼睛图标），备份见 " + filepath.Join(a.cfg.DataDir, "initial_token.txt"))
	case "reset":
		token, err := newToken()
		if err != nil {
			fatal("生成 Token 失败", err)
		}
		if err := a.st.SaveSettings(ctx, map[string]string{
			"call_token_hash": sha256Hex(token),
			"call_token_enc":  a.encToken(token),
		}); err != nil {
			fatal("写入 Token 失败", err)
		}
		path := filepath.Join(a.cfg.DataDir, "initial_token.txt")
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			fatal("写入 Token 文件失败", err)
		}
		_ = a.st.InsertAudit(ctx, store.AuditEntry{Actor: "api", Action: "reset_token", ObjectType: "token"})
		fmt.Println("新 Token（旧值立即失效，可在 WebUI 再次查看）:")
		fmt.Println("  " + token)
	default:
		fmt.Println("未知子命令:", sub)
	}
}

func printKV(raw map[string]string, keys []string) {
	for _, k := range keys {
		v := raw[k]
		if v == "" {
			v = "-"
		}
		if k == "token_last_used_at" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				v = time.Unix(n, 0).Format("2006-01-02 15:04:05") + " (" + v + ")"
			}
		}
		fmt.Printf("  %s = %s\n", k, v)
	}
}

// ---------- settings ----------

func cmdSettings(args []string) {
	a := boot(false)
	ctx := context.Background()
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list":
		raw, err := a.st.LoadSettingsRaw(ctx)
		if err != nil {
			fatal("读取设置失败", err)
		}
		for _, k := range sortedKeys(raw) {
			v := raw[k]
			if k == "call_token_hash" || k == "call_token_enc" || k == "webui_password_hash" {
				v = "***"
			}
			fmt.Printf("%-22s = %s\n", k, v)
		}
	case "get":
		if len(args) < 2 {
			fatal("用法: settings get KEY", nil)
		}
		v, err := a.st.GetSetting(ctx, args[1])
		if err != nil {
			fatal("读取失败", err)
		}
		fmt.Println(v)
	case "set":
		if len(args) < 3 {
			fatal("用法: settings set KEY VALUE", nil)
		}
		if err := validateSetting(args[1], args[2]); err != nil {
			fatal("取值非法: "+err.Error(), nil)
		}
		if err := a.st.SetSetting(ctx, args[1], args[2]); err != nil {
			fatal("保存失败", err)
		}
		fmt.Printf("%s = %s 已保存（≤2s 内热加载生效）\n", args[1], args[2])
	default:
		fmt.Println("未知子命令:", sub)
	}
}

// validateSetting 只覆盖会导致运行期异常的关键项（完整校验留给 WebUI 阶段）。
func validateSetting(k, v string) error {
	switch k {
	case "retry_max":
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 5 {
			return fmt.Errorf("retry_max 需为 0–5")
		}
	case "channel_budget_ms", "channel_timeout_ms":
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("%s 需为正整数毫秒", k)
		}
	case "wait_low_ms", "wait_normal_ms", "wait_high_ms":
		if _, err := strconv.Atoi(v); err != nil {
			return fmt.Errorf("%s 需为整数毫秒", k)
		}
	case "wait_default_level":
		if v != "low" && v != "normal" && v != "high" {
			return fmt.Errorf("wait_default_level 只能是 low/normal/high")
		}
	case "global_qps":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return fmt.Errorf("global_qps 需为 1–1000")
		}
	case "dedup_max":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			return fmt.Errorf("dedup_max 需为 1–20")
		}
	}
	return nil
}

// ---------- reset-password ----------

// cmdResetPassword 在忘记 WebUI 密码时兜底：直接改库，并踢掉所有在线会话。
func cmdResetPassword(args []string) {
	a := boot(false)
	ctx := context.Background()

	var pw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pw = args[0]
	} else {
		p, err := newToken()
		if err != nil {
			fatal("生成随机密码失败", err)
		}
		// 生成一个够强、方便手抄的密码：nh-xxxxxxxxxxxxxxxx
		pw = "nh-" + strings.TrimPrefix(p, "nh_")[:16]
		fmt.Println("未提供密码，已随机生成一个：")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
	if err != nil {
		fatal("生成密码摘要失败", err)
	}
	if err := a.st.SaveSettings(ctx, map[string]string{
		"webui_password_hash": string(hash),
		"password_changed_at": strconv.FormatInt(time.Now().Unix(), 10),
	}); err != nil {
		fatal("写入新密码失败", err)
	}
	n := a.st.DeleteAllSessions(ctx)
	_ = a.st.InsertAudit(ctx, store.AuditEntry{
		Actor: "cli", Action: "password.reset", ObjectType: "session",
		AfterJSON: fmt.Sprintf(`{"revoked_sessions":%d}`, n),
	})
	fmt.Println("新密码:", pw)
	fmt.Printf("已注销全部 WebUI 会话（%d 个），请用新密码登录。\n", n)
}

// ---------- send ----------

func cmdSend(args []string) {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	target := fs.String("target", "", "目标（组名或通道名）")
	title := fs.String("title", "", "标题")
	content := fs.String("content", "", "正文")
	link := fs.String("link", "", "链接")
	wait := fs.String("wait", "normal", "等待档位 low|normal|high")
	fs.Parse(args)

	if *target == "" || *content == "" {
		fatal("必须提供 -target 与 -content", nil)
	}
	doSend(boot(true), *target, *title, *content, *link, *wait)
}

func doSend(a *app, target, title, content, link, wait string) {
	if a.eng == nil {
		eng, err := engine.New(a.st, a.kr, logx.New("info"), a.senders, a.http)
		if err != nil {
			fatal("加载配置快照失败", err)
		}
		a.eng = eng
	}
	ctx := context.Background()
	out := a.eng.Notify(ctx, engine.Request{
		Target: target, Title: title, Content: content, Link: link,
		Wait: wait, Kind: model.KindManualRetry, SourceIP: "cli", UserAgent: "notify-hub-cli",
	})
	fmt.Printf("HTTP %d  errcode=%d  errmsg=%s\n", out.Status, out.ErrCode, out.ErrMsg)
	if out.RequestID != "" {
		fmt.Println("request_id =", out.RequestID)
	}
	if out.FallbackUsed != "" {
		fmt.Println("fallback_used =", out.FallbackUsed)
	}
}

// ---------- helpers ----------

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		fatal("JSON 序列化失败", err)
	}
	return b
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func fatal(msg string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s: %v\n", msg, err)
	} else {
		fmt.Fprintf(os.Stderr, "错误: %s\n", msg)
	}
	os.Exit(1)
}
