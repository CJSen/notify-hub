# notify-hub

一个 HTTP 接口，把通知扇出到所有渠道。

自托管通知网关：单二进制 + SQLite + 内嵌 WebUI，无需额外依赖，也不用为每个渠道写一遍对接代码。

## 特性

- **一次调用，多路投递** —— 发给分组（group），组内所有启用的通道并行发送
- **兜底不丢消息** —— 全部通道失败时，自动补发到指定兜底通道
- **单二进制** —— Go + 纯 Go SQLite（`CGO_ENABLED=0`），可交叉编译，6 个平台开箱即用
- **插件化通道** —— 每个渠道是独立目录（后端 + 前端资源），`go generate` 自动注册
- **开箱可用** —— 内嵌中英双语管理台，扫码即可创建机器人，不用手抄凭据
- **可运维** —— 投递日志与重发、限流、重复内容抑制、通道健康自检、定时兜底演练

## 快速开始

任选一种方式：Docker（服务器推荐）、从 [Releases](https://github.com/CJSen/notify-hub/releases) 下载压缩包，或从源码构建。

### Docker

镜像 `ghcr.io/cjsen/notify-hub:latest`（`linux/amd64` + `linux/arm64`），每次 Release 后由 GitHub Actions 自动构建推送。

`docker run`：

```bash
docker run -d \
  --name notify-hub \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/data:/data" \
  ghcr.io/cjsen/notify-hub:latest
```

`docker compose`（可直接使用仓库根目录的 [`docker-compose.yml`](./docker-compose.yml)）：

```yaml
services:
  notify-hub:
    image: ghcr.io/cjsen/notify-hub:latest
    container_name: notify-hub
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - ./data:/data
```

```bash
docker compose up -d
```

数据持久化在宿主 `./data`（容器内 `/data`）；镜像已内置 `NH_DATA_DIR=/data`、`NH_LISTEN=0.0.0.0:8080`，无需再写 `entrypoint` 或挂载二进制。前面有 nginx 反代时追加环境变量 `NH_TRUST_PROXY=1`。镜像基于 `scratch`，容器内没有 shell，查看数据文件请直接在宿主的 `./data` 目录操作。

### 二进制 / 源码构建

从 Releases 下载对应平台的压缩包，或从源码构建：

```bash
make build          # 产出 ./notify-hub
./notify-hub serve  # 默认监听 0.0.0.0:8080
```

### 首次启动

首次启动会打印两项信息，务必保存（二进制方式写在运行目录的 `data/`，Docker 方式写在宿主的 `./data/`）：

```
WebUI 尚未初始化，请打开根路径完成创建管理员密码
  一次性初始化令牌: xxxx   （同时写入 data/setup_token.txt）
首次启动：调用 Token 已生成   （同时写入 data/initial_token.txt）
```

打开 <http://localhost:8080>，用初始化令牌设置管理员密码，然后新建通道、按需建分组。

## 发送通知

```bash
curl -X POST http://127.0.0.1:8080/api/v1/notify \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -H "X-Source: ci" \
  -d '{
    "target": "ops",
    "title": "构建失败",
    "content": "仓库: demo-api\n分支: main\n提交: 3f2a1b",
    "link": "https://ci.example.com/b/1287"
  }'
```

```json
{ "errcode": 0, "errmsg": "ok" }
```

`target` 可以是通道名或分组名。部分通道成功返回 `207`，全部失败返回 `500`；`title`、`content`、`link` 全通道统一为纯文本。

### 接口

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/healthz` | 存活检查 |
| `GET` | `/readyz` | 就绪检查（SQLite 可读） |
| `GET` | `/api/v1/targets` | 列出可投递的通道与分组 |
| `POST` | `/api/v1/notify` | 发送通知 |

管理接口在 `/admin/api/*`，仅 WebUI 会话可用。

## 支持的通道

| 通道 | 接入方式 |
| --- | --- |
| QQ 机器人 | 扫码绑定 / 引导获取 openid，Bot API 投递 |
| Telegram | Bot Token + chat_id |
| 钉钉 | 企业内部应用机器人，扫码创建应用 |
| 飞书 | 企业自建应用，扫码创建并挑选目标 |
| Discord | Bot Token + 频道 ID |
| Slack | Bot Token 或 Incoming Webhook |
| 邮件 | SMTP |
| 示例通道 | 插件开发模板，默认不启用（`internal/provider/provider_demo`） |

新增渠道只需实现 `contract.Provider`、放好 `meta.json`，再 `make generate` 完成注册，参考 `internal/provider/provider_demo`。

## 命令行

```bash
notify-hub serve                                 # 启动服务
notify-hub send -target ops -content "hello"     # 本机直接发一条
notify-hub token info|reset                      # 查看 / 重置调用 Token
notify-hub channel add|list|show|enable|disable|test|rm
notify-hub group add|list|add-channel|rm-channel|rm
notify-hub fallback set|unset|show               # 全局兜底通道
notify-hub settings list|get|set                 # 查看 / 修改运行配置
notify-hub reset-password                        # 忘记管理员密码时重置
```

## 构建

需要 Go（版本见 `go.mod`）。跨平台编译统一交给 `build.sh`：

```bash
make all                          # win / linux / mac × amd64 / arm64，产出 dist/ 与 SHA256SUMS
make mac                          # 只编译 macOS
make linux ARCHS=arm64            # 指定架构
./build.sh -p linux/amd64 -p windows/arm64 --no-archive -o /tmp/out
```

版本号唯一真源是根目录 `VERSION` 文件，构建时自动同步到 `internal/api/version_gen.go`。把 `VERSION` 改成新版本并打上同名 tag（如 `v1.2.3`），GitHub Actions 会自动构建 6 个平台并发布 Release，随后基于 Release 中的 Linux 二进制构建多架构镜像推送到 GHCR（`ghcr.io/cjsen/notify-hub`）。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NH_LISTEN` | `0.0.0.0:8080` | 监听地址 |
| `NH_DATA_DIR` | `./data` | 数据目录（数据库、主密钥、Token 备份） |
| `NH_MASTER_KEY` | 空 | base64 编码的 32 字节密钥；留空则自动生成 `data/master.key` |
| `NH_TRUST_PROXY` | `false` | 是否信任反代的 `X-Forwarded-For` |
| `NH_TZ` | 系统时区 | 业务时区，影响日志与自检时间 |

其余配置（限流、兜底、通道凭据）都在 WebUI 里改，即时生效。备份只需整个 `data/` 目录：`master.key` 丢失后，库内加密字段无法恢复。
