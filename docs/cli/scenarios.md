---
slug: /cli/scenarios
sidebar_label: 独立场景
sidebar_position: 2
---

# 独立场景

先用 `mcbot --help` 确认当前构建包含以下四个子命令。选择一个空目录，依次执行前三条命令即可完成离线检查。

```sh
mcbot init
mcbot validate
mcbot doctor --json
```

`init` 在当前目录独占创建 `scenario.yaml`，遇到已有文件会返回 `CONFIG_EXISTS`。四个子命令都支持指定相对路径或绝对路径。要生成相同计划的 JSON 文件，可运行 `mcbot init "本地 场景.json"`，然后执行 `mcbot validate "本地 场景.json"`。

`doctor` 显示程序版本、平台、配置来源和离线能力检查结果。省略路径时优先检查当前目录的 `scenario.yaml`，文件不存在时检查内嵌示例（`source=example`）。显式指定的文件缺失会报错。诊断不会连接服务器，也不判断服务端权限或玩家状态。

确认测试服已启动且已获授权后，核对地址和协议，再执行下列命令。示例连接本机 1.20.1 离线测试服，等待首次位置，选择第三个快捷栏槽位，再等待半秒并退出。

```sh
mcbot run scenario.yaml --json
```

按声明顺序逐组、逐名登录，每名 Bot 完成后退出再启动下一名，任一步失败即停止。写包为异步操作，退出前会为最近的动作留出 25 毫秒，`move_to` 额外预留一个 50 毫秒的物理更新周期。这段时间计入总时限。建议为观察结果预留 `wait`。退出码 0 表示客户端完成了操作，业务验收以服务端记录为准。

## 输出和退出码

四个子命令均支持 `--help` 和 `--json`。普通模式将错误写入标准错误流。JSON 模式向标准输出写一条结果，包含 `command`、`ok`、`message`。失败时另含 `code` 和 `at`，数组下标从 0 开始，重复键按字节或行列定位。输出不回显文件路径、用户名、地址、命令或服务端拒绝原文。

| 退出码 | 含义 |
| --- | --- |
| 0 | 命令完成 |
| 1 | 创建或写入失败、连接中断、动作失败或运行超时 |
| 2 | 参数错误、目标已存在、配置不可读或预检未通过 |
| 130 / 143 | 收到并处理 SIGINT / SIGTERM |

## 配置文件 v1

手写 YAML 和程序生成的 JSON 共用[编辑器 Schema](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/scenario.schema.json)。在编辑器里把本地同版本的 Schema 关联到场景文件即可。程序内嵌这份 Schema，离线校验还会检查端口、跨组重名、步骤引用的动作能力和超时关系。

```yaml
schemaVersion: 1
server:
  address: "127.0.0.1:25565"
  protocol: "1.20.1"
profile:
  loader: vanilla
groups:
  - name: local
    usernames: [DemoBot]
run:
  timeoutMs: 60000
scenario:
  key: demo
  steps:
    - id: spawn
      type: wait_spawn
    - id: select
      type: switch_item
      slot: 2
    - id: settle
      type: wait
      durationMs: 500
```

- 文件按扩展名解析，支持 `.yaml`、`.yml`、`.json`。使用单份 UTF-8 文档，最多 1 MiB、32 层嵌套。字段区分大小写，拒绝未知字段、重复键、显式空值、YAML 锚点、引用、合并键和显式标签。数值用 JSON 十进制写法。
- 文件显式值优先，缺省字段使用内置默认值。数组保持声明顺序。不会合并环境变量、旧启动参数或 Worker 配置。文件中无需凭据，只支持离线模式登录。
- `server.address` 必填，包含端口，IPv6 地址用方括号。协议默认 763，可填 763–774 的协议号或支持的游戏版本字符串。游戏版本请加引号，避免 YAML 把它解析成小数。
- 画像默认 `vanilla`。也可选择 `forge`、`fabric` 或 `neoforge`，并提供 `mods` 标识数组和 `channels` 通道数组。画像用于消息协商，不加载真实模组。
- 分组名、场景键、步骤标识以小写字母开头，可含小写字母、数字和短横线，最长 64 个字符。分组名不可重复，步骤标识在场景内唯一。所有组共 1–64 个用户名，不区分大小写查重。每名 Bot 使用同一份 1–100 步的场景。
- 时间单位均为整数毫秒。`run.timeoutMs` 限制整次执行，范围 100–86400000，默认 60000。每步可设 `timeoutMs`，范围 100–3600000。默认命令 10000、等待 `wait` 3600000、其余 30000。总时限优先。

| 步骤 type | 参数与语义 |
| --- | --- |
| `wait_spawn` | 等待服务端首次下发位置 |
| `wait` | `durationMs` 为 1–3600000，且不能超过步骤超时 |
| `send_command` | `command` 为以 `/` 开头的单行命令，不支持模板，避免误发聊天消息 |
| `switch_item`、`use_item` | 前者指定 `slot` 为 0–8，后者可指定 `hand` 为 0 或 1，默认主手 0 |
| `move`、`look`、`look_move` | 移动需要 `x/y/z`，转向需要 `yaw/pitch`，组合动作需要两组参数 |
| `move_to` | 指定 `x/y/z`，可选非负 `radius`，省略或填 0 时为 0.6。设置移动目标后继续执行，不等待到达 |
| `attack`、`interact_entity` | 指定正整数 `entityId` |
| `swing`、`respawn`、`close_window` | 无额外参数 |
