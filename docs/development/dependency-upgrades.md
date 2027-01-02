---
slug: /dependencies
sidebar_label: 依赖与兼容矩阵
sidebar_position: 1
---

# mcproto 依赖升级与回退

mcproto 负责协议编解码和握手。mcbot 通过 `go.mod` 选择协议库版本，交付 CLI、Go SDK 和 Worker。两仓库独立手动发布。上游推出新标签后，已安装的 mcbot 二进制保持原样。

## 兼容矩阵

| mcbot | 实际 mcproto | 普通 IPC / Worker | 验证范围 |
| --- | --- | --- | --- |
| [v0.17.0](https://github.com/wcpe/mcbot/releases/tag/v0.17.0) | v0.12.0 | 逐行 JSON，无版本协商 / 0.2.0 | Windows amd64 发布产物，嵌入依赖、IPC、JSON Worker、Forge 游戏阶段对照和回退 |
| [v0.18.0](https://github.com/wcpe/mcbot/releases/tag/v0.18.0) | [v0.13.0](https://github.com/wcpe/mcproto/releases/tag/v0.13.0) | 逐行 JSON，无版本协商 / 0.2.0 | Windows amd64 发布包、Go SDK、固定版本安装、JSON 与 gRPC Worker。Linux amd64、macOS amd64 和 arm64 核对嵌入信息和[发布摘要](https://api.github.com/repos/wcpe/mcbot/releases/tags/v0.18.0) |
| [v0.19.0](https://github.com/wcpe/mcbot/releases/tag/v0.19.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | 五平台清单校验。Windows 和 Linux amd64 下载版安装与回退 |
| [v0.20.0](https://github.com/wcpe/mcbot/releases/tag/v0.20.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | 五平台清单校验。Windows 和 Linux amd64 下载版安装。Linux 容器连接 Folia 1.20.1 和 Paper 1.21.1，amd64 原生、arm64 模拟 |
| [v0.21.0](https://github.com/wcpe/mcbot/releases/tag/v0.21.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | 多架构 OCI 归档、五平台安装文档和 Linux 容器验收 |
| [v0.22.0](https://github.com/wcpe/mcbot/releases/tag/v0.22.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | GitHub 来源证明、CycloneDX 物料和公共 npm 可信发布流程 |
| [v0.23.0](https://github.com/wcpe/mcbot/releases/tag/v0.23.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | 单一 npm 包名、五个平台版本和 macOS 交叉编译分发 |
| [v0.24.0](https://github.com/wcpe/mcbot/releases/tag/v0.24.0) | v0.13.0 | 逐行 JSON，无版本协商 / 0.2.0 | 真实渠道消费验收和独立安装核对 |
| [v0.25.0](https://github.com/wcpe/mcbot/releases/tag/v0.25.0) | v0.13.0 | IPC v1、版本协商和异步动作生命周期 / 0.2.0 | `accepted` 表示受理，终态为 `completed`、`failed`、`cancelled` 或 `timeout`。请求按连接代次隔离 |
| [v0.34.0](https://github.com/wcpe/mcbot/releases/tag/v0.34.0) | v0.13.0 | IPC v1、按连接代次报告生命周期 / 0.2.0 | 消息订阅与等待接入前的回退版本 |
| [v0.35.0](https://github.com/wcpe/mcbot/releases/tag/v0.35.0) | [v0.14.0](https://github.com/wcpe/mcproto/releases/tag/v0.14.0) | IPC v1、[消息订阅与等待](../ipc/messages.md) / 0.2.0 | 763 和 767 的聊天、系统消息、动作栏、历史游标、取消和重连隔离 |
| [v0.36.0](https://github.com/wcpe/mcbot/releases/tag/v0.36.0)、[v0.36.1](https://github.com/wcpe/mcbot/releases/tag/v0.36.1) | [v0.15.0](https://github.com/wcpe/mcproto/releases/tag/v0.15.0) | IPC v1、[二进制插件消息](../ipc/payloads.md) / 0.2.0 | 763 的 Forge 队列满处理，763 和 767 的频道声明与消息隔离，768 的连续重配置、频道重申、旧发送函数失效和 NeoForge 超限应答 |
| [v0.38.0](https://github.com/wcpe/mcbot/releases/tag/v0.38.0) | [v0.17.1](https://github.com/wcpe/mcproto/releases/tag/v0.17.1) | IPC v1、Worker 0.2.0 | Java 1.7.2 至 26.4.1 的 86 个正式版和 54 个稳定协议。按游戏版本名或协议号查询能力 |
| v0.37.0 | [v0.16.0](https://github.com/wcpe/mcproto/releases/tag/v0.16.0) | IPC v1、[背包查询与订阅](../ipc/inventory.md) / 0.2.0 | 763 和 767 的全量、单槽、光标与快捷栏，独立模块构建及回退边界 |

消费工具按目标版本核对协议依赖。v0.38.0 的 `version --json` 应报告 `mcprotoVersion` 为 `v0.17.1`，`mcprotoReplaced` 为 `false`。回退 v0.37.0 时同时恢复 mcproto v0.16.0，不再使用新增协议和动作字段。用 `consume` 回退到 v0.36.0 或 v0.36.1 时应报告 v0.15.0，回退到 v0.35.0 时仍应报告 v0.14.0，回退到 v0.34.0 时应报告 v0.13.0。各版本均拒绝本地替换。

mcproto v0.16.0 提供严格的窗口解码、独立光标和直接背包更新，支持宽窗口编号。点击和关窗沿用原 API，无效参数、组件与连接阶段检查更严格。回退到 v0.36.0 或 v0.36.1 时同时恢复旧二进制或 SDK 和依赖，停止背包订阅与查询。仅降级协议库会缺少 `DecodeContainerEvent` 等接口。

mcproto v0.15.0 按[连接阶段与频道规则](https://mcproto.wcpe.top/session/plugin-messages)校验插件消息。使用 `Bot.Connect` 或 `Bot.ConnectContext` 完成登录和配置。测试对端也需要按协议完成握手，不能直接用裸连接发送游戏包。频道应为 `namespace:path`，配置和游戏阶段的上行数据至多 32,767 字节。重配置时旧轮次的发送函数失效，标准注册与注销公告只派发变化的频道。

NeoForge 配置协商可能在其他频道应答。必要应答超长或队列已满时，mcbot 关闭该连接，停止确认配置结束。Go 调用方可以通过 `errors.Is` 区分 `session.ErrPayloadTooLarge` 和 `session.ErrQueueFull`。

回退时同时恢复旧程序及其依赖。v0.35.0 仍支持消息订阅与等待，但不包含 mcproto v0.15.0 的阶段校验。v0.34.0 未提供这些消息扩展，控制端应先探测 `wait_message` 动作和 `message` 订阅能力。只将当前源码的协议库降至 v0.13.0 会缺少消息解码接口。

候选 SDK 在 Folia 1.20.1（协议 763）与 Paper 1.21.1（协议 767）上覆盖原版、Fabric、Forge、NeoForge。服务端检查登录、品牌、通道、持续在线和两轮双向插件消息。原版用例通过公开 API 声明 vanilla 品牌和测试通道。此矩阵只覆盖普通服务端上的客户端画像，未验证完整模组服务端或图形界面。

### 如何确认一项修复已经进入 mcbot

以 Forge 游戏阶段的 `fml:handshake` 为例。先看实际二进制，再检查该路径的回包。旧版没有版本子命令，对它只用 Go 工具读取清单。

```bash
go version -m ./mcbot-old
go version -m ./mcbot-candidate
./mcbot-candidate version --json
```

1. 对照 `mod github.com/wcpe/mcbot`、`dep github.com/wcpe/mcproto`、`vcs.revision` 和目标平台。v0.17.0 的 Windows amd64 发布产物依赖 v0.12.0。以 v0.18.0 为例，应显示 v0.13.0，且没有 `=>` 替换。候选 JSON 的 `mcprotoVersion` 与内嵌清单应一致。
2. 在 mcbot 仓库执行 `GOWORK=off go test -count=1 -run '^TestForgePlayAcknowledgement$' ./e2e`。独立对端依次发送注册表、配置和模组数据消息，用后续心跳确定响应边界。v0.12.0 的实现静默消费。v0.13.0 对前两条各返回一次确认 99，第三条没有确认。
3. SDK 消费者还要在自己的模块内执行 `go list -m github.com/wcpe/mcbot github.com/wcpe/mcproto`，并核对最终程序的 `go version -m`。其他依赖可能使 Go 选中更高版本。

## 升级清单

- 先确认上游标签已发布，阅读变更记录。核对受影响的游戏版本、阶段、公开 API、错误语义、资源开销以及是否改变 IPC 或 Worker 契约。
- 按需单独提出依赖升级 PR，写明原组合、候选组合、可用回退标签或摘要、行为差异及迁移措施。依赖变更只包含目标模块和确有必要的传递依赖，解释每项额外差异。保留开发用 `go.work`，独立验证时禁用它。
- 下面用 v0.17.1 示范。命令使用 Bash，PowerShell 会话应先设置 `$env:GOWORK = 'off'`，完成后还原原值。

```bash
export GOWORK=off
go mod edit '-require=github.com/wcpe/mcproto@v0.17.1'
go mod tidy
git diff -- go.mod go.sum
go mod verify
go list -mod=readonly -m -json github.com/wcpe/mcproto
go run -p=2 ./internal/testrun
```

- 执行[独立构建检查](../../README.md#独立构建检查)的冷、热缓存两轮。核对外部 SDK、实际安装、IPC 和 Worker。按变更范围补充独立协议对端、真实服务端与资源基准。真服只使用本次服务端 Harness 写出的 `build/mc-testkit/results/*.properties` 判定。缺少结果、错误场景或过期结果均不能验收。
- 更新本表和 [CHANGELOG](../../CHANGELOG.md) 的 Unreleased 段。PR 给出脱敏结论与复现方法。原始日志、结果和产物留在 `.tmp/`。合并后由维护者按需手动发布，下游按需切换。

## 发布决策

`release` 只有[手动入口](../releases/distribution.md#手动发布与恢复)。工作流选择主线上的最高稳定版，扫描此后的提交，使用最高级别。采用 squash 时以最终提交标题和正文中的 `BREAKING CHANGE:` 或 `BREAKING-CHANGE:` 声明为准。当前提交已有稳定标签时直接核对该版本。

| 变更 | 标题示例 | 单独出现时 |
| --- | --- | --- |
| 内部维护、测试依赖、暂不交付的更新 | `chore(deps): 更新测试依赖` | 跳过 |
| 只有生产依赖变化，需要分发兼容修订 | `build(deps): 升级协议库以交付握手修订` | patch |
| 应用层兼容修复或性能改进 | `fix(bot): 修正登录失败退出码`、`perf(bot): 减少状态分配` | patch |
| 新增兼容能力 | `feat(bot): 增加版本查询` | minor |
| 破坏现有 API、参数、事件或行为语义 | `feat(ipc)!: 调整事件结构` | major，必须列出迁移步骤和回退限制 |

纯依赖更新按实际影响选择。若改变已有契约，使用破坏性变更标记并提供迁移说明。`docs`、`test` 和 `chore` 单独出现时不触发发布。开发期不预定下一版本号。

发布时将 Unreleased 条目归入实际标签和日期，记录 mcproto 版本、控制接口、平台、验证范围、迁移说明、产物摘要链接及上一可用版本。发布后再核对下载产物与固定版本安装结果，更新矩阵并保留旧行。下游按需固定新版本并独立验收。

## 固定版本切换与回退

带清单的发行版本请先按[安装指南](../installation/README.md)准备独立目录。下文也覆盖没有版本子命令的旧版。

1. 使用独立目录保存旧版与候选版，记录平台、校验和、启动配置及工作目录。用发布清单核对下载摘要。本地候选以本次构建的 SHA-256 固定，勿用 `latest`。在隔离目录演练时，可将两个文件分别命名为 `mcbot-old` 和 `mcbot-candidate`，Windows 另加 `.exe`。例如在仓库根执行 `GOWORK=off go build -mod=readonly -trimpath -o .tmp/mcbot-candidate ./cmd/mcbot`。
2. 暂停新任务，等待现有 bot 退出。记录旧版 `go version -m`。普通 `-ipc` 输入 `{"cmd":"ping"}` 和 `{"cmd":"quit"}` 两行，依次核对 `ready`、`pong` 与退出码 0。v0.25.0 还应在退出前收到 `exiting`。Worker 核对 `worker-ready` 中的版本、代次和能力。
3. 将启动路径切到已核对摘要的候选文件，重启并核对版本、依赖和握手。按目标场景验证协议及真服结果。出现依赖不符、接口不兼容、服务端断言失败或进程无法收尾时停止推广。
4. 回退时停止新进程，恢复原路径、原配置和固定的旧文件。再次核对摘要、实际依赖、握手、服务端结果和进程退出。若发生不可逆数据变更，先按迁移说明恢复相容数据。不要移动或覆盖已发布标签。
5. 以旧版升级协议库为例，参照组合是 `v0.17.0 / v0.12.0 → 本地候选 / v0.13.0 → v0.17.0 / v0.12.0`。回退后应恢复原摘要及原有的静默行为。分别记录三个阶段的控制接口与协议观察结果。

若旧文件丢失，可按原平台重新下载相同的发布产物。下面的 PowerShell 示例只在新建的临时目录中保存和校验文件。

```powershell
$ErrorActionPreference = 'Stop'
$dir = New-Item -ItemType Directory -Path (Join-Path '.tmp' ([guid]::NewGuid().ToString())) -Force
$file = Join-Path $dir.FullName 'mcbot-windows-amd64.exe'
$release = gh api repos/wcpe/mcbot/releases/tags/v0.17.0 | ConvertFrom-Json
$asset = $release.assets | Where-Object { $_.name -eq 'mcbot-windows-amd64.exe' }
if ($LASTEXITCODE -ne 0 -or $release.tag_name -ne 'v0.17.0' -or !$asset.digest) { throw '无法取得对应发布记录' }
gh release download v0.17.0 --repo wcpe/mcbot --pattern $asset.name --output $file
if ($LASTEXITCODE -ne 0) { throw '无法取得产物' }
if ("sha256:$((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash)" -ne $asset.digest) { throw '摘要不符' }
go version -m $file
```

通过 Go 安装的 CLI 可在独立 `GOBIN` 中执行 `go install github.com/wcpe/mcbot/cmd/mcbot@v0.17.0`。本地重新编译的文件应核对模块版本、依赖和平台，字节摘要可能与 Release 不同。SDK 消费者恢复升级前的 `go.mod` 与 `go.sum`，重建应用并核对实际选中版本。

## 静态编解码与构建体积

默认 CLI、Worker 和 SDK 通过 mcproto 的 `DecodeEntityEvent` 处理相对移动和视角移动。协议 4、5、47 的定点位移及 777 起的插值步统一用 `DeltaBlocks` 换算。每个连接只保存可变的追踪状态，同一协议共享只读布局。全部稳定协议与版本别名可直接使用。

如果应用直接调用 `genproto.Lookup` 或 `DecodeTypedClientbound`，需要显式导入对应的生成包。要一次注册全部协议的静态包，可用 `go build -tags=fullcodecs ./cmd/mcbot`。该选项会增加体积，不增加可连接的游戏版本。可用 `go test -tags=fullcodecs ./bot` 检查注册表。

## 带坐标的首次传送确认

协议 777–779 首次进服时，mcbot 调用 mcproto v0.17.1 的 `ConfirmPosition`。协议库把无坐标、无视角的状态帧与带绝对姿态的确认一起入队，避免队列只容纳第一帧。后续普通传送只发送确认。验证时应分别检查压缩开启和关闭时的首包顺序、出生坐标及服务端移动告警。

如需回退到升级前的开发组合，请同时恢复 mcbot 主线提交 `9b4c6eb` 中的首次状态发送逻辑、安装校验及 mcproto v0.17.0 的模块清单和校验和。仅降级依赖会缺少首次状态同步。已发布的 mcbot v0.37.0 仍按 mcproto v0.16.0 验证。
