---
slug: /cli
sidebar_label: 命令行参考
sidebar_position: 1
---

# 命令行参考

除单独注明外，以下示例基于 v0.25.0。先按[安装指南](../installation/README.md)准备可执行文件，用 `mcbot -h` 查看本机参数。仅在获授权的测试环境使用，先确认单个客户端能进服，再调整并发数。

如果帮助列出 `init`、`validate`、`doctor` 和 `run`，可按[独立场景指南](scenarios.md)使用 YAML 或 JSON 编排动作。

## 查询版本

v0.18.0 起支持离线查询。更早的程序请使用 `go version -m <可执行文件>`，避免将 `version` 作为普通启动参数传入。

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

## 检查场景所需的动作

v0.25.0 及更早版本没有这条命令。先确认 `mcbot -h` 的用法中列出了 `capabilities`。

```sh
mcbot capabilities --protocol 1.21.1 --require switch_item,command --json
```

离线预检通过时退出码为 0。协议或动作不受支持时退出码为 2。连接后可以通过普通 IPC 的 `capabilities` 指定 Bot 的 `id` 和 `required_actions`，检查当前能否发起动作。详见[场景开始前的能力查询](../ipc/README.md#场景开始前的能力查询)。

## 选择入口

- **直连 CLI** 按 `-count`、`-ramp`、`-protocol` 和行为参数直接启动机器人。
- **普通 IPC** 用 `mcbot -ipc` 启动进程。由父进程逐行发送 JSON，创建机器人时在 `spawn` 中提供地址和游戏协议。详见 [IPC 契约](../ipc/README.md)。
- **JianManager Worker** 由控制端按 Worker 契约启动，支持 stdio 和 gRPC。普通 IPC 的 `negotiate` 与 Worker 握手不能互换。动作差异见[动作对照表](../ipc/action-contract.md)。

## 直连示例

```sh
# 在本地测试服上使用加载器画像
mcbot -addr 127.0.0.1:25565 -protocol 1.20.1 -modsim forge -modchannels test:sync
mcbot -addr 127.0.0.1:25565 -protocol 1.21.1 -modsim neoforge -modchannels test:sync

# 在已有的临时目录中记录直连指标，按设定速率尝试登录
mcbot -addr 127.0.0.1:25565 -protocol 1.21.1 -count 6 -ramp 2 -metrics .tmp/metrics.jsonl
```

分片时每个进程使用相同的总数、协议和分片数，分片下标从 0 开始。下面两条命令分别在两个终端执行，各自负责 3 个序号。登录速率独立计入各进程。

```sh
mcbot -protocol 1.21.1 -count 6 -shard-count 2 -shard-index 0 -ramp 1
mcbot -protocol 1.21.1 -count 6 -shard-count 2 -shard-index 1 -ramp 1
```

## 参数一览

| 参数 | 默认 | 说明 |
|---|---|---|
| `-addr` | 127.0.0.1:25565 | 服务器地址 |
| `-count` | 1 | 机器人数量 |
| `-protocol` | 763 | Java 1.7.2 至 26.4.1 的正式版本名或清单协议号，例如 1.7.2 对应 4，1.21.1 对应 767，26.4.1 对应 779 |
| `-auth` | offline | 认证方式，支持 offline/online |
| `-prefix` | bot | 用户名前缀 |
| `-ramp` | 6 | 每秒登录速率 |
| `-move` | true | 拟真移动开关 |
| `-modsim` | | 加载器画像，支持 forge、fabric 和 neoforge |
| `-mods` | | 模拟安装的 mod 列表（逗号分隔） |
| `-modchannels` | | 额外宣告的自定义通道 |
| `-chat` | 0 | 聊天间隔秒数（0=不聊天） |
| `-metrics` | | 指标 jsonl 输出文件 |
| `-ipc` | false | stdin/stdout JSON IPC 模式 |
| `-shard-index`/`-shard-count` | 0/1 | 分布式分片 |
| `-index-offset` | 0 | 用户名起始序号偏移，多批次共用序号空间时使用 |
| `-move-hz` | 20 | 移动发包频率，取值 1 到 20 Hz |
| `-mix` / `-spread` | 空 / false | 按比例分配行为、按方向散布 |
| `-combat` / `-auto-respawn` | false | 追击与自动重生 |
| `-dig` | 空 | 挖掘目标坐标，格式 `x,y,z` |
| `-cpuprofile` | 空 | CPU 分析文件路径 |
| `-bench` | false | 资源基准模式 |
| `-jitter` | true | 登录错峰抖动 |

`-modsim` 选择的是客户端画像，不会改变协议号或安装模组。普通 Bukkit/Paper/Folia 不发加载器握手时，三种画像均可在 play 阶段宣告 `minecraft:brand` 和对应通道。763 直接进入 play。764 起 Fabric（配置通道时）和 NeoForge 还会在 configuration 阶段注册通道。仅在收到服务端相应请求时才进行专属协商。`-mods`、`-modchannels` 需配合 `-modsim` 使用。

直连 CLI 接受数字协议号或精确游戏版本。地址需带主机和有效端口。错误诊断写入标准错误，父进程可用下表区分失败阶段。

## 退出码

| 退出码 | 条件 | 处理方式 |
| --- | --- | --- |
| 0 | 查询成功、直连按计划结束、普通 IPC 的 `quit` 或 EOF、JSON Worker 的 EOF | 另行核对各 Bot 的事件和服务端结果 |
| 1 | 直连出现连接失败、超时或意外断线，控制管道失败，或 Worker 无法启动 | 直连检查 `CONNECT_FAILED`、`CONNECT_TIMEOUT`、`CONNECT_ENDED`。管道和收尾检查 `input_error`、`output_error`、`output_timeout`、`output_overflow`、`output_frame_too_large`、`shutdown_timeout`。Worker 检查 `WORKER_LISTEN_FAILED`、`WORKER_SERVE_FAILED` |
| 2 | 参数缺失或配置无效，包括不支持的协议和离线能力预检失败 | 按 `CLI_INVALID_ARGUMENT`、`game_protocol_unsupported` 或预检错误码修正输入，再启动 |
| 130 / 143 | 进程收到可捕获的中断 / 终止信号 | Unix 上分别对应 SIGINT 和 SIGTERM。Windows 强制结束进程时无法保证有收尾事件 |

直连模式会等其余 Bot 结束后汇总退出码。普通 IPC 和 Worker 允许独立管理多个 Bot，某个连接失败或动作被拒绝时进程继续运行。普通 IPC 的最后一行、请求关联和关闭时限见[错误与退出](../ipc/README.md#错误与退出)。

## 在线认证

直连时使用 `-auth online`，Worker 使用 `auth: "online"`。在进程启动前通过受控环境注入 `MCBOT_ONLINE_ACCESS_TOKEN` 和 `MCBOT_ONLINE_SELECTED_PROFILE`。请勿把值写入命令、示例文件或日志。只有在使用合成测试数据时才将 `MCBOT_SESSION_JOIN_ENDPOINT` 指向本地测试替身。详见[安全政策](../../SECURITY.md)。

## 验收

`attack_until` 可以观察客户端收到的生命值变化、受击动画和死亡状态。核对实际伤害、击杀或方块变化时，请从服务端采集对应事件。在 mc-testkit 场景中，最终结果取自服务端 harness 的结果文件。
