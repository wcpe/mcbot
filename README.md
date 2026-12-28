# mcbot

基于 [mcproto](https://github.com/wcpe/mcproto) 的 Minecraft 压测机器人与编排工具。单进程数百 bot 并发、拟真移动、mod 客户端模拟、stdin/stdout JSON IPC 外部编排——为服务器性能压测与协议行为验证而生。

[![Release](https://img.shields.io/github/v/release/wcpe/mcbot)](https://github.com/wcpe/mcbot/releases)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![Security](https://img.shields.io/badge/security-policy-blue)](SECURITY.md)

## 特性

- **极致轻量**：实测 per-bot 534.6KB 内存（Paper 1.21.11/774 在线态），300 bot 单核 22% CPU
- **拟真行为**：三态移动状态机（步行/驻留/冲刺）20hz 发包、聊天、挖掘/攻击/容器/物品全动作原语、可选背包/窗口状态模型
- **mod 客户端模拟**：`-modsim forge/fabric/neoforge` 一键画像，自定义 mod 列表与通道宣告，Forge/NeoForge 真机进服验证通过
- **正版验证**：`-auth online` 接入 session join、RSA/AES 登录加密和本地 mock 验证，令牌只从环境变量读取
- **压测编排**：ramp 登录速率控制、分批分片（多机分布式）、登录错峰抖动、metrics jsonl 指标流
- **IPC 模式**：stdin/stdout JSON 行协议，任意语言脚本可远程驱动 bot 群，协议见 [普通 JSON IPC 契约](docs/ipc.md)，动作参数见 [动作执行语义](docs/action-contract.md)
- **崩溃隔离**：单 bot panic 不拖垮整群——压测数据始终有效

## 项目边界

mcbot 是应用层机器人和编排工具。它使用 [mcproto](https://github.com/wcpe/mcproto) 完成 Minecraft 协议连接，负责 bot 生命周期、动作、普通 IPC、Worker 和场景调度。服务端业务结果、方块变化、伤害、窗口状态和压测 PASS 或 FAIL 需要由真实服务端或 harness 判定，客户端动作完成事件不替代服务端判定。

## 安装

推荐从 [v0.25.0 Release](https://github.com/wcpe/mcbot/releases/tag/v0.25.0) 下载本机程序、`manifest.json` 和 `checksums.txt`，按 [Windows](docs/installation.md#windows) 或 [Linux 与 macOS](docs/installation.md#linux-与-macos) 的步骤校验后运行。下载版无需 Go 或 Node.js，三个文件即可带到离线机器。

已有 Go 1.26.2 或更高版本时，可固定 CLI 版本安装到 Go 的默认命令目录。若需保留旧版，请先按[分目录安装](docs/installation.md#用-go-安装-cli)指定 `GOBIN`。

```bash
go install github.com/wcpe/mcbot/cmd/mcbot@v0.25.0
```

在 Go 应用中调用机器人请看 [Go SDK](docs/installation.md#go-sdk)。[安装指南](docs/installation.md)还提供渠道选择、PATH 排查、升级、回退和卸载步骤。公共 npm 与 GitHub Packages 统一使用 [`@wcpe/mcbot` 一个包名](docs/distribution.md#npm-cli)，入口自动选择系统对应的版本。两个 npm 源和 GHCR 可按[可信发布指南](docs/trusted-publishing.md)分别手动启用。选择包源或[双架构镜像](container/README.md)前先核对该渠道的已发布版本与摘要。

## 查询版本

下列命令适用于包含版本查询功能的构建。已发布的 v0.25.0 可直接用 `version --json` 或 `go version -m <可执行文件>` 核对协议库，旧版会将位置参数当作普通启动参数。

```bash
mcbot version
mcbot --version
mcbot version --json
mcbot --version --json
```

查询在创建机器人、启动 Worker 和读取认证配置前完成，可离线执行。成功返回 0，JSON 模式只向标准输出写一个对象。与运行参数混用返回 2。

| 字段 | 含义 |
| --- | --- |
| `version`、`build` | 源码构建为 `dev`、`development`。固定版本模块安装为模块版本、`module`。发布构建的注入标签与主模块版本一致时为标签、`release` |
| `moduleVersion` | Go 嵌入的主模块版本，可能是含 `+dirty` 的伪版本。不得据此推算下一次发版 |
| `mcprotoVersion`、`mcprotoReplaced` | 实际协议库版本和是否使用显式替换。本地源码显示 `local`，只通过工作区引入时替换标记可以为 false |
| `revision`、`modified` | Git 修订、构建时工作树是否有改动。未嵌入时分别为 `unknown`、`null` |
| `goos`、`goarch` | 二进制目标系统与架构 |
| `ipc` | 普通 IPC 的 `transport` 与版本，以及 `workerVersion`、`workerTransports`、`workerFeatures` |

未识别的版本字符串显示 `unknown`。版本输出用于核对构建内容，产物来源还需核对发布清单和摘要。连接游戏的协议号仍通过 `-protocol` 指定。

## 使用

```bash
# 100 个 bot 压测本地服，每秒 6 个登录
mcbot -addr 127.0.0.1:25565 -count 100 -protocol 763 -ramp 6

# 用加载器画像连接普通服务器：按服务器游戏版本选择协议，不需要服务端安装模组
mcbot -addr 127.0.0.1:25565 -protocol 1.20.1 -modsim forge -modchannels test:sync
mcbot -addr 127.0.0.1:25565 -protocol 1.21.1 -modsim neoforge -modchannels test:sync

# 分布式分片：3 机各起一片，合起来是 300 bot 完整群
mcbot -count 300 -shard-count 3 -shard-index 0  # 机器一
mcbot -count 300 -shard-count 3 -shard-index 1  # 机器二
mcbot -count 300 -shard-count 3 -shard-index 2  # 机器三

# 指标采集 + IPC 外部编排
mcbot -metrics metrics.jsonl -ipc

# online-mode，凭据只从环境变量读取
$env:MCBOT_ONLINE_ACCESS_TOKEN = "<access-token>"
$env:MCBOT_ONLINE_SELECTED_PROFILE = "<uuid>"
mcbot -auth online -addr 127.0.0.1:25565 -count 1
```

## 参数一览

| 参数 | 默认 | 说明 |
|---|---|---|
| `-addr` | 127.0.0.1:25565 | 服务器地址 |
| `-count` | 1 | 机器人数量 |
| `-protocol` | 763 | 游戏版本或协议号；1.20.1 = 763，1.21.1 = 767，1.21.2/1.21.3 = 768，1.21.11 = 774 |
| `-auth` | offline | 认证方式，支持 offline/online |
| `-prefix` | bot | 用户名前缀 |
| `-ramp` | 6 | 每秒登录速率 |
| `-move` | true | 拟真移动开关 |
| `-modsim` | | mod 加载器模拟: forge/fabric/neoforge |
| `-mods` | | 模拟安装的 mod 列表（逗号分隔） |
| `-modchannels` | | 额外宣告的自定义通道 |
| `-chat` | 0 | 聊天间隔秒数（0=不聊天） |
| `-metrics` | | 指标 jsonl 输出文件 |
| `-ipc` | false | stdin/stdout JSON IPC 模式 |
| `-shard-index`/`-shard-count` | 0/1 | 分布式分片 |
| `-bench` | false | 资源基准模式 |
| `-jitter` | true | 登录错峰抖动 |

`-modsim` 选择的是客户端画像，不会改变协议号或安装模组。普通 Bukkit/Paper/Folia 不发加载器握手时，三种画像均可在 play 阶段宣告 `minecraft:brand` 和对应通道。763 没有 configuration；764 起 Fabric（配置通道时）和 NeoForge 还会在 configuration 阶段注册通道。仅在收到服务端相应请求时才进行专属协商。`-mods`、`-modchannels` 需配合 `-modsim` 使用。

直连 CLI 接受数字协议号或精确游戏版本，不自动猜测目标版本。参数或画像无效返回退出码 2，连接失败或意外掉线返回 1，正常结束返回 0。

online-mode 使用 `MCBOT_ONLINE_ACCESS_TOKEN` 与 `MCBOT_ONLINE_SELECTED_PROFILE`。
测试环境可以设置 `MCBOT_SESSION_JOIN_ENDPOINT` 指向本地 HTTP mock。JianManager gRPC/IPC 配置使用 `auth: "online"`，凭据仍从同一组环境变量读取。

`attack_until` 优先使用客户端实体快照中的生命值下降、受击动画和死亡状态作为可信证据。外部 `damage`、`kill`、探针信号仍可作为服务端权威增强证据。

## 独立构建检查

在仓库根目录用 Go 自带的测试工具执行，开发机可保留联调用的 `go.work`。

```bash
GOWORK=off go test -count=1 -tags=standalone -timeout=12m -v ./internal/standalone
```

PowerShell 在当前终端先设置 `$env:GOWORK = 'off'`，再执行同一条 `go test` 命令。恢复联调时还原原来的环境变量。

检查会拒绝本地路径替换，核对模块清单、校验和、实际选中的 mcproto 和 CLI 内嵌依赖。它还会核对版本查询与 Worker 握手，启动普通 IPC，执行外部 SDK 消费测试、临时 `go install`、全量 Go 测试（含 gRPC Worker 握手）及 `go vet`。消费测试通过临时文件代理装载当前平台的候选源码和已校验的依赖，使用隔离的安装目录，保留开发机上的 mcbot。

要验证冷缓存，将 `GOMODCACHE` 和 `GOCACHE` 分别指向两个空的绝对目录，再运行检查。首次运行需能访问已声明的依赖。复用这两个目录再次执行可验证已有缓存路径。

[PR 工作流](.github/workflows/ci.yml)使用只读仓库权限，依次检查格式、静态分析、独立消费、全量和竞态测试，再生成五个平台的候选文件。Windows x64、Linux x64 和 Linux arm64 在对应系统上运行验收。两个 macOS 版本由 Linux 交叉编译，保留下载和包管理器分发，CI 只做[文件与安装选择校验](docs/distribution.md#pr-检查与原生运行)。

## 版本与发布

在 Actions 中从 `main` 手动运行 `release`。默认 `preview` 只预演，`publish` 通过全部检查后发布，`resume` 需要指定已有标签。合并 PR 和上游 mcproto 发版都不会触发 mcbot 发布。详见[发布决策与中断恢复](docs/distribution.md#手动发布与恢复)。

从 v0.19.0 起提供 Windows amd64、Linux 和 macOS 的 amd64 与 arm64 共五个程序，以及 `manifest.json` 和 `checksums.txt`。详见[平台映射与离线校验](docs/distribution.md)。

查看[兼容矩阵、依赖升级与回退](docs/dependency-upgrades.md)及[变更记录](CHANGELOG.md)。需要复现某个组合时请固定 mcbot 标签或二进制摘要。

## 文档与协作

- [文档索引](docs/README.md)
- [贡献指南](CONTRIBUTING.md)
- [安全政策](SECURITY.md)
- [支持说明](SUPPORT.md)
- [变更记录](CHANGELOG.md)

## License

[MIT](LICENSE)
