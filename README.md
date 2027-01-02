# mcbot

[中文文档](https://mcbot.wcpe.top/) · [快速上手](https://mcbot.wcpe.top/#先跑一次) · [变更记录](CHANGELOG.md)

[![Release](https://img.shields.io/github/v/release/wcpe/mcbot)](https://github.com/wcpe/mcbot/releases)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![Security](https://img.shields.io/badge/security-policy-blue)](SECURITY.md)

mcbot 是用 Go 编写的 Minecraft Java 版无头机器人。用命令行启动一组玩家，用标准输入输出编排动作，或在 Go 应用中直接使用 `bot` 包。底层协议、版本数据和加载器协商由 [mcproto](https://github.com/wcpe/mcproto) 提供。

[v0.38.0](https://github.com/wcpe/mcbot/releases/tag/v0.38.0) 使用 mcproto v0.17.1，覆盖 Java 1.7.2 至 26.4.1 的 86 个正式版、54 个协议。参见[原版验收与能力边界](docs/development/vanilla-compatibility.md)。

## 先跑一次

已安装 Node.js 和 npm 时，可从公共 npm 源直接检查指定版本。首次运行需要联网获取包，版本查询不会连接游戏服务器。

```sh
npx --yes @wcpe/mcbot@0.38.0 version --json
```

输出应包含 `version` 为 `v0.38.0`、`mcprotoVersion` 为 `v0.17.1` 和本机平台。npm 用户只需安装 `@wcpe/mcbot`，入口会选择对应平台的版本。要使用下面的 `mcbot` 命令，请任选一种安装方式。

| 使用环境 | 安装方式 |
| --- | --- |
| 无 Go 或 Node.js、需要离线部署 | 下载 [v0.38.0](https://github.com/wcpe/mcbot/releases/tag/v0.38.0) 的平台程序、`manifest.json` 和 `checksums.txt`，按 [Windows](docs/installation/README.md#windows) 或 [Linux 与 macOS](docs/installation/README.md#linux-与-macos) 指南校验 |
| 公共 npm | `npm install -g --include=optional @wcpe/mcbot@0.38.0` |
| GitHub Packages | [在独立项目中配置源和读取权限](docs/releases/distribution.md#github-packages)，本地安装后用 `npx --no mcbot` |
| Go 1.26.2 或更高版本 | `go install github.com/wcpe/mcbot/cmd/mcbot@v0.38.0`。嵌入应用请看 [Go SDK](docs/installation/README.md#go-sdk) |
| Linux 容器 | 按[容器指南](container/README.md)验证 OCI 归档或已发布的镜像摘要 |

## 检查 IPC

以下命令不需要游戏服。启动进程，向它发送两行 JSON，确认依次收到 `ready`、`pong` 和 `exiting`，并以状态码 0 退出。

**PowerShell**

```powershell
@('{"cmd":"ping"}', '{"cmd":"quit"}') | mcbot -ipc
$LASTEXITCODE
```

**Bash**

```bash
printf '%s\n' '{"cmd":"ping"}' '{"cmd":"quit"}' | mcbot -ipc
echo $?
```

`ready` 表示进程可以接收指令。要创建机器人，请按 [IPC 契约](docs/ipc/README.md)发送 `spawn` 并等待 `connected`。需要请求关联、超时和取消时先协商 IPC v1。需要区分登录、首次出生和重生时，先检查支持的事件，再在 `spawn` 中[开启生命周期事件](docs/ipc/README.md#bot-生命周期事件)。若 `capabilities` 返回 `event_stream`，还可以按连接[订阅方块变化和位置校正](docs/ipc/README.md#事件订阅与流量控制)。

如果 `mcbot -h` 已列出 `capabilities`，还可以在启动场景前[离线预检必需动作](docs/cli/README.md#检查场景所需的动作)，连接后按 Bot 的当前状态查询可用性。

需要等待服务端主动发来的就绪通知时，参阅[消息订阅与等待](docs/ipc/messages.md)。先检查 `wait_message` 能力，使用连接代次和消息游标处理早到的通知。

需要收发二进制[插件消息](docs/ipc/payloads.md)时，先订阅应答频道，再向服务器声明频道。按连接和订阅分发下行数据，由服务端验证业务结果。

## 连接本地服务器

在自有或获授权的离线测试服试用。下例适用于本机 Java 版 1.21.1，启动一个机器人并关闭自动移动。按 Ctrl+C 结束。

```sh
mcbot -addr 127.0.0.1:25565 -protocol 1.21.1 -count 1 -move=false
```

`-protocol` 按游戏版本选择，1.21.1 对应 767，1.21.11 对应 774。请在服务端核对玩家是否进服。加载器画像能宣告品牌和通道，不会安装模组或渲染 GUI。客户端的 `completed` 只说明本地动作完成。接入 mc-testkit 时，以服务端 harness 结果文件判定业务成败。

## 下一步

如果 `mcbot --help` 已列出 `init`，可在空目录运行 `mcbot init`、`mcbot validate` 和 `mcbot doctor --json`。准备好本地测试服后，用 `mcbot run scenario.yaml` 执行[独立场景](docs/cli/scenarios.md)。

当 `mcbot run --help` 包含 `--profile` 和 `--set` 时，可在多组 Bot 间[共享画像和步骤](docs/cli/scenarios.md#共享画像和步骤)，也可在同一场景中[编排顺序、并行与重复](docs/cli/scenarios.md#控制步骤)。

要让多名玩家按批次进服并等待同组成员，可使用[分组与屏障](docs/cli/scenarios.md#分组与屏障)。先用 `mcbot validate groups.yaml --json` 离线检查成员序号、批次和启动时间。

测试服能返回选项或确认消息时，可用[等待响应与提取字段](docs/cli/responses.md)把每名 Bot 收到的值传给后续动作。用 `mcbot validate --help` 确认当前程序支持 `wait_response`。

需要在异常退出前清理测试状态时，参阅[失败处理与执行摘要](docs/cli/failure.md)。可以为幂等查询设置重试上限，分别检查主场景和清理结果。业务成败仍由服务端判定。

- [CLI 参数、加载器画像和分片](docs/cli/README.md) · [动作执行语义](docs/ipc/action-contract.md) · [文档索引](docs/README.md)
- [安装、回退与卸载](docs/installation/README.md) · [兼容矩阵](docs/development/dependency-upgrades.md) · [问题排查](SUPPORT.md)
- [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) · [私密安全报告](SECURITY.md) · [MIT 许可证](LICENSE)

## 独立构建检查

在仓库根目录用 Go 自带的测试工具执行，开发机可保留联调用的 `go.work`。

```bash
GOWORK=off go run -p=2 ./internal/testrun
```

PowerShell 在当前终端先设置 `$env:GOWORK = 'off'`，再执行同一条 `go run` 命令。恢复联调时还原原来的环境变量。默认只启动独立检查，由它运行一次全量测试。详见[测试产物管理](docs/development/test-artifacts.md)。

检查会拒绝本地路径替换，核对模块清单、校验和、实际选中的 mcproto 和 CLI 内嵌依赖。它还会核对版本查询与 Worker 握手，启动普通 IPC，执行外部 SDK 消费测试、临时 `go install`、全量 Go 测试（含 gRPC Worker 握手）及 `go vet`。消费测试通过临时文件代理装载当前平台的候选源码和已校验的依赖，使用隔离的安装目录，保留开发机上的 mcbot。

要验证冷缓存，将 `GOMODCACHE` 和 `GOCACHE` 分别指向两个空的绝对目录，再运行检查。首次运行需能访问已声明的依赖。复用这两个目录再次执行可验证已有缓存路径。

[PR 工作流](.github/workflows/ci.yml)使用只读仓库权限，依次检查格式、静态分析、独立消费、全量和竞态测试，再生成五个平台的候选文件。Windows x64、Linux x64 和 Linux arm64 在对应系统上运行验收。两个 macOS 版本由 Linux 交叉编译，保留下载和包管理器分发，CI 只做[文件与安装选择校验](docs/releases/distribution.md#pr-检查与原生运行)。

## 版本与发布

合并 PR 或上游发布 mcproto 均不会自动发布 mcbot。维护者在 `main` 手动运行 [release](.github/workflows/release.yml)，默认 `preview` 预演，`publish` 正式发布，`resume` 恢复已有标签。各包渠道单独选择。

[变更记录](CHANGELOG.md) · [发行与恢复](docs/releases/distribution.md#手动发布与恢复) · [可信发布](docs/releases/trusted-publishing.md)
