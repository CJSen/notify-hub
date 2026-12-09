# 从 demo 写一个通道插件

本目录是一个**能跑的最小通道**，也是**写新插件的起手模板**：把消息以 JSON POST 到任意 HTTP 端点。

它默认 `generate: false`（编译期停用）：不出现在侧栏、「新增通道」下拉里也看不到，但代码永远参与 `go build` / `go test`。这样模板本身不会污染线上，又能防止它随时间腐烂。

读这篇的顺序：先跑起来 → 看每个文件管什么 → 复制改名 → 按你的平台改造 → 测试 → 上线前检查。
架构细节（Registry、编译期发现、契约全集）见 `docs/provider-plugin.md`，对外投递接口见 `docs/API.md`。
> `docs/` 目前在 `.gitignore` 内，只在本机可见；换机器看代码就够：`internal/provider/contract/` 是契约全集。

---

## 1. 目录里每个文件管什么

| 文件 | 职责 | 派生新插件时 |
|---|---|---|
| `meta.json` | 插件身份与展示信息，生成器与运行时共读同一份 | 必改 |
| `plugin.go` | 实现 `contract.Provider`：`New`、`Sender`、`DefaultConfig`、`SecretFields`、`Init`/`Close` | 基本不动 |
| `config.go` | 类型化配置：`ParseConfig` / `Defaults` / `Validate` / `SecretKeys` | 必改 |
| `sender.go` | 实现 `adapter.Sender`：真正把消息发给平台 | 必改 |
| `api.go` | 插件自带的管理 API（`/probe`、`/send-test`） | 按需改 |
| `routes.go` | 路由注册 + 内嵌 WebUI | 不动 |
| `webui/` | 插件自己的管理页（`index.html` + `app.js` + `app.css` + `i18n.js` + `docs.html` + `<name>.svg`） | 必改 |
| `plugin_test.go` | 契约测试 + 假上游联调 | 应改 |

数据流：主控收到 `POST /api/v1/notify` → 按 `target` 找到通道 → 从 `adapter.Registry` 按 `channel_type` 找到 `Sender` → `Validate` → 等令牌 → `Send(ctx, cfg, msg)` → 记录结果。

---

## 2. 派生一个新插件

### 四条硬规则（不满足就生成失败）

1. 目录 `internal/provider/<name>/`，且 **目录名 = 包名 = `meta.json.name`**，匹配 `^[a-z][a-z0-9_-]{0,31}$`。
2. 目录内必须有 `meta.json`。
3. 包内必须有且仅有一个 `func New(env *contract.Env) contract.Provider`。
   参数类型必须**字面**写成 `*contract.Env`——生成器做的是静态文本校验，`import` 别名会被判为缺失。
4. 目录内至少有一个非测试的 `.go` 文件。

其余约束：

- 目录名以 `.` 或 `_` 开头的直接跳过（Go 本来也会忽略这类目录）。
- 保留名不能用：`contract`、`registry`、`gen`、`webui`、`internal`、`testdata`（生成器 `gen/main.go` 的 `reservedDirs`，会跳过目录）与 `providers`、`api`、`admin`、`static`、`assets`（注册中心 `registry/registry.go` 的 `reserved`，会与公共 API / 静态资源路径冲突）。两套都要避开，目录名撞上任意一套都会注册失败。
- `channel_type` 在**已启用**的插件之间必须唯一。撞车会在生成期报错；绕过它的后果是 `adapter.Registry` 静默覆盖，表现为线上某类通道被另一个插件接管。

### 操作步骤

```bash
cp -r internal/provider/provider_demo internal/provider/my_hook

# 1) 目录名已改；2) 包名：把 package provider_demo 全部换成 package my_hook
# 3) meta.json：name / display_name / short_name / description / version
#    需要时再显式写 channel_type

make generate && make build
```

生成器输出会列出收录的 Provider 与各自的 `channel_type`，这是排查「为什么没出现」的第一手信息：

```
gen-providers: 已生成 internal/provider/register_gen.go（N 个 Provider: ..., my_hook）
gen-providers: channel_type: ..., my_hook=my_hook
```

---

## 3. 逐个文件改造

### 3.1 `meta.json`

```json
{
  "name": "my_hook",
  "display_name": "我的渠道",
  "short_name": "HOOK",
  "description": "一句话说明这条通道干什么",
  "version": "0.1.0",
  "category": "chat",
  "channel_type": "my_hook",
  "generate": true,
  "i18n": {
    "en": {
      "display_name": "My channel",
      "description": "One line describing this channel"
    }
  }
}
```

| 字段 | 说明 |
|---|---|
| `name` | 插件标识，必须等于目录名与包名 |
| `display_name` | 界面展示名，省略回落为 `name` |
| `short_name` | 页头徽标短名，省略回落为 `display_name` |
| `description` | 「新增通道」下拉里的一句话 |
| `version` | 展示用，建议与功能同步递增 |
| `category` | 分组标签，展示用 |
| `channel_type` | `channels.type` 的落库值。**省略即等于 `name`**，这是默认路径；只有类型要与插件名脱钩时才写（如 `telegram` → `telegram_bot`）。一旦有存量通道数据，改它等于让老数据失联 |
| `generate` | 缺省 `true`；`false` = 编译期停用（不注册、页面不挂载、代码与数据都保留） |
| `i18n.en` | 英文展示元数据覆盖块，只写与中文默认值不同的字段（`display_name` / `short_name` / `description`）。**必须提供英文的 `display_name`**，否则 `TestPluginMetaHasEnglish` 失败；展示元数据不走前端词表 |

### 3.2 `config.go`：把 `cfg["xxx"]` 收进类型化结构

持久化的仍是 `map[string]string`（加密存在 `channels.config_enc`）。这里只做「解析 → 校验 → 使用」的中间层，`Sender` 里只跟 `Config` 打交道。

要改三处：

```go
type Config struct {
    BaseURL string // 换成你平台的字段：bot_token / chat_id / webhook_url ...
    Secret  string
}

func ParseConfig(m map[string]string) Config { /* 读键 + TrimSpace */ }
func Defaults() map[string]string            { /* 只补缺省，不覆盖用户输入 */ }
func Validate(c Config) error                { /* 只做形态校验，可达性交给 /probe */ }
func SecretKeys() []string                   { /* 见下 */ }
```

**密钥键名决定三件事**：配置接口不回填明文、更新时留空表示不修改、审计日志打码成 `***`。规则集中在 `internal/mask`：

- 命中后缀 `_token` `_secret` `_password` `_key` `_apikey` `_passwd`，或精确命中 `app_secret` `secret` `token` `password` `api_key` `client_secret` `app_key` → 视为密钥。
- 命中 `webhook_url` `callback_url` `hook_url` 或以 `_webhook` 结尾 → 视为「凭证型地址」：可回填，但审计打码（拿到地址就能冒充服务端发消息）。
- 都不命中 → 必须实现 `contract.SecretFieldsProvider`（即 `SecretKeys()`）显式声明，否则密钥会明文回填。demo 里 `auth_token` 已命中规则，仍然显式声明了一次，作为示例。

### 3.3 `sender.go`：`Send` 只做五件事

```go
func (s *Sender) Send(ctx context.Context, cfg map[string]string, msg adapter.Message) (adapter.Result, error)
```

1. `ParseConfig` + `Validate`，配置不合法直接返回 `adapter.NewError(adapter.ErrConfig, ...)`。
2. `adapter.BuildText(msg)` 拼正文，`adapter.Truncate(text, maxChars, msg.Link != "")` 截断到平台上限，并把 `truncated` 写进 `Result`（前端会标「已截断」）。
3. 序列化成平台要求的报文；鉴权头/签名在这里加。
4. 用 `s.client()` 发请求——它优先用主控注入的共享 `http.Client`（统一超时、代理），单测里回落默认客户端。
5. 按状态码分类错误（见下表），其余情况返回 `Result{}` 表示成功。

| 上游返回 | 返回的错误种类 | 引擎行为 |
|---|---|---|
| 5xx、429 | `ErrRetryable` | 退避重试 |
| 401、403 | `ErrConfig` | 不重试，提示改凭据/权限 |
| 其它 4xx | `ErrInvalid` | 不重试，提示内容或参数被拒 |
| 网络错误、超时 | `ErrRetryable` | 退避重试 |

另外三个方法也要按平台改：

- `MaxChars()` / `Rate()`：平台硬上限，与通道配置里的本地令牌桶无关（本地只能调低，不能超过它）。
- `RateKey(cfg)`：令牌桶分桶键。demo 按目标地址分桶（同端点共享桶，不同端点互不影响）；飞书按 `app_id`、telegram 按 `chat_id`。
- `Type()`：返回 `channel_type`，由 `meta.json` 传入，别再写一份常量。

平台需要异步换 token、扫码绑定的，参考 `provider/qq/`、`provider/feishu_bot/register.go`：把「取凭据」放在 `Plugin.Init` 或插件的自有 API 里，`Send` 保持短路径。

### 3.4 `api.go` + `routes.go`：插件自带管理接口

```go
func (p *Plugin) RegisterRoutes(r contract.Router) {
    r.HandleFunc("POST /probe", p.handleProbe)
    r.HandleFunc("POST /send-test", p.handleSendTest)
}
```

- 路径写相对的，主控自动加 `/admin/api/providers/<name>` 前缀，并套上会话与 CSRF 校验。
- **必须显式带 method**，否则启动即失败（`contract.Router` 的硬性约定）。
- 处理函数用 `p.env.Admin`（`DecodeJSON` / `OK` / `Fail` / `Audit`）统一响应格式与审计，别自己 `w.WriteHeader`。
- `WebUI()` 返回内嵌资源根目录。返回 `nil` = 不提供独立页面；这种情况下插件也不会出现在「新增通道」的平台选择器里。
- 只实现 `Provider` 而不实现 `Sender()` 的插件不会出现在通道类型下拉里——那种形态只适合纯管理类插件。

### 3.5 `webui/`：只写本平台特有的部分

六个文件，无构建步骤：

- `index.html`：页面骨架，公共样式来自 `/assets/app.css`，公共脚本来自 `/assets/plugin.js`（必须放在你的 `app.js` 之前），随后是 `i18n.js`（插件词表）与 `app.js`。
- `app.js`：列表怎么渲染、表单有哪些字段、保存前校验什么。请求、CSRF、toast、抽屉、只读态、嵌入适配全部来自 `NH`。
- `app.css`：只放页面骨架样式（`.plg-*`），不要覆盖主控的组件样式。
- `i18n.js`：本插件独有的英文词条，通过 `NH_I18N_ADD` 合并；公共词条在 `/assets/i18n.provider.js`。
- `docs.html`：接入文档，中英双语两块，详见 `internal/provider/contract/docs.go`。
- `<name>.svg`：文件名必须等于插件名，主控侧栏按此拉图标。

四条约定：

1. 表单字段的键名与 `config.go` 的 `ParseConfig` 保持一致，改一处必改另一处。
2. 密钥输入框永远先清空再占位提示「已配置，留空则不修改」，提交时**不带上该键**（主控据此保留旧值）。
3. 只读明细用 `NH.readonly('dw-channel', true)`（传元素 id，不是选择器），别自己逐个禁用控件。
4. **不要手写「查看文档」按钮**：`/assets/plugin.js` 会按插件名与 `/providers` 的 `docs` 字段自动注入到抽屉头部，只有本插件确实带 `docs.html` 时才出现。手写会导致复制模板后链接指向别的插件，且没有运行时报错；`TestPluginDocsButtonNotHandwritten` 会拦住它。

---

## 4. 前端公共能力速查（`NH`）

| 能力 | 用途 |
|---|---|
| `NH.api(path, opts)` | `/admin/api` 下的公共接口：通道、分组、投递日志 |
| `NH.papi(path, opts)` | 本插件自己的接口，前缀自动补 |
| `NH.toast(msg, kind)` | `ok` / `warn` / `err` 三类提示 |
| `NH.esc(s)` | 所有插入 `innerHTML` 的动态文本都要过它 |
| `NH.qs` / `NH.qsa` | 选择器简写 |
| `NH.icon(id, cls)` | 引用 `/assets/icons.svg` 里的图标 |
| `NH.health(c)` | 通道状态徽标（正常/未激活/异常/已禁用） |
| `NH.relTime(ts)` | 「3 分钟前」 |
| `NH.copy(text)` | 复制，Clipboard 优先，失败回落 `execCommand` |
| `NH.overlay` / `NH.drawer` | 抽屉与模态共用遮罩，`wire()` 统一处理 `[data-close]`、遮罩点击、Esc |
| `NH.readonly(id, on)` | 整块切换只读明细 |
| `NH.embed` | 被主控 iframe 嵌入时隐藏返回按钮、增删改后通知外壳刷新计数 |
| `NH.openFromQuery(openForm)` | 处理主控带过来的 `?new=1` / `?edit=<id>` / `?view=<id>` |
| `NH.groups.mount(el, list, selected)` | 渲染「所属分组」多选胶囊 |
| `NH.groups.pick(el)` | 读选中的分组 id，直接塞进 `body.groups` |

`NH.groups` 是唯一会写 DOM 的公共能力——分组是主控侧的数据，渲染规则不该每个插件各抄一份。三行接上（demo 目前**没有**分组字段，需要时照抄）：

```html
<span class="f-label">所属分组 <span class="tag">可选 · 多选</span></span>
<div class="chips" id="pf-groups"></div>
```

```js
state.groups = (await api('/groups')).groups;        // loadAll 里，和 /channels 一起取
NH.groups.mount('#pf-groups', state.groups, channel); // openForm 里，channel 可为 null
// saveChannel 的 body 里：
groups: NH.groups.pick('#pf-groups'),
```

`groups` 的语义：不传该键 = 不修改成员关系，传 `[]` = 清空，传 id 数组 = 覆盖。

---

## 5. 测试

`plugin_test.go` 用 `httptest.NewServer` 起一个假上游，不打真实网络。四个测试点值得照抄：

| 测试 | 锁住什么 |
|---|---|
| `TestPluginContract` | `New` 非空、`Name` 与 `Metadata.Name` 一致、生命周期可调用、实现了 `Sender()`（否则下拉里看不到） |
| `TestSecretFields` | 密钥键名与 `SecretKeys()` 一致，改名时不会静默漏掉 |
| `TestValidate` | 必填项、地址形态的边界 |
| `TestSend` / `TestSendErrorKind` | 报文与鉴权头正确；4xx/5xx 分类正确（分类错了会导致「本该重试的不重试」） |

```bash
go test ./internal/provider/provider_demo/          # 只跑本插件
go test ./internal/provider/...                     # 全量（含契约测试）
```

---

## 6. 上线前检查清单

- [ ] 目录名 / 包名 / `meta.json.name` 三者一致，且不是保留名（生成器 + 注册中心两套）
- [ ] `channel_type` 没和别的插件撞车（看 `make generate` 的输出）
- [ ] `meta.json.generate` 是 `true`，且 `i18n.en` 至少覆盖 `display_name`
- [ ] `webui/<name>.svg` 文件名等于插件名（侧栏图标）
- [ ] `webui/docs.html` 中英双语块 + `data-title-en` 齐全；互链只指向已注册插件，否则 404
- [ ] `index.html` 是 `<html data-page="provider">`，五段脚本顺序正确（公共 i18n → 公共 provider i18n → plugin.js → 插件 i18n → app.js）
- [ ] 密钥键名命中 `internal/mask` 规则，或已实现 `SecretKeys()`
- [ ] `Sender.Validate` 能拦住空值与错形态，且不会误拒合法输入
- [ ] 错误分类正确：429/5xx 返回 `ErrRetryable`
- [ ] `MaxChars` / `Rate` 与平台真实上限一致
- [ ] 前端字段键名与 `ParseConfig` 对齐；密钥留空时不提交该键
- [ ] `index.html` 里没有手写的「查看文档」按钮（由 `/assets/plugin.js` 按插件名注入）
- [ ] `go vet ./... && go test ./...` 通过；`node scripts/i18n-check.mjs` 全绿（词表与元数据闸门）
- [ ] 新建通道 → 保存并测试 → 投递日志里看到 `ok`，且配置接口不回明文

---

## 7. 常见坑

| 症状 | 原因 |
|---|---|
| `go generate` 报「缺少统一构造函数」 | `New` 的参数写成了 import 别名，或签名不是 `func New(env *contract.Env) contract.Provider` |
| 报「name 字段与目录名不一致」 | 复制模板时只改了目录名或只改了 meta |
| 生成成功但下拉里没有本插件 | `generate: false`；或没实现 `Sender()`；或没有 `WebUI()` |
| `TestPluginMetaHasEnglish` 失败 | `meta.json` 漏了 `i18n.en` 块，或没覆盖 `display_name` |
| 侧栏图标是默认占位 | 缺 `webui/<name>.svg`，或文件名与插件名不一致 |
| 英文界面露出中文文案 | 界面词条漏进 `webui/i18n.js`，或 `index.html` 没按五段顺序加载 |
| 点文档 404 | 文档互链指向未注册（`generate: false`）的插件；`DocsHandler` 只认 registry 里的名字 |
| 页面 404 | 插件未注册（路由未挂载），先重新 `make generate && make build` 并重启 |
| 保存后密钥变空 | 提交时把空字符串当新值发了；正确做法是留空就不带该键 |
| 密钥明文回填 | 键名不在 `internal/mask` 规则里，且没实现 `SecretKeys()` |
| 「查看文档」点开是别的插件 | 在 `index.html` 里手写了按钮，`href` 里的插件名忘改；该按钮现由公共 `plugin.js` 注入，删掉手写那行即可 |
| 老通道突然发不出去 | 改了 `channel_type`，而存量数据的 `type` 还是旧值 |
| 两个插件互相“抢”通道 | `channel_type` 撞车，`adapter.Registry` 静默覆盖；生成期本应报错，别绕过 |

---

## 8. 想看更复杂的实现

| 插件 | 值得看的地方 |
|---|---|
| `provider/telegram` | 最小但完整：topic/thread、消息预览开关、限流分桶 |
| `provider/qq` | 扫码创建机器人、异步发现目标 openid、二维码轮询 |
| `provider/feishu_bot` | OAuth Device Flow 建应用、`tenant_access_token` 缓存与失效重试、全量列举群与可见用户 |

本机文档（未入库）：`docs/provider-plugin.md` 讲架构与契约，`docs/API.md` 讲对外投递接口（鉴权、错误码、响应头、重试语义）。
入库且永远可信的是代码：`internal/provider/contract/`、`internal/provider/gen/main.go`、`internal/mask/mask.go`。
