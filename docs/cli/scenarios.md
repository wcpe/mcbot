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

默认按声明顺序逐组、逐名登录，每名 Bot 完成后退出再启动下一名。配置[分组与屏障](#分组与屏障)可以改变启动顺序和并发。写包为异步操作，退出前会为最近的动作留出 25 毫秒，`move_to` 额外预留一个 50 毫秒的物理更新周期。这段时间计入总时限。建议为观察结果预留 `wait`。退出码 0 表示客户端完成了操作，业务验收以服务端记录为准。

## 输出和退出码

运行场景时，`--json` 输出的 `summary` 会记录成员、步骤、请求和收尾结果。配置 `onFailure`、`cleanup` 或查询重试前，先阅读[失败处理与执行摘要](failure.md)。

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
- 文件显式值优先，缺省字段使用内置默认值。数组保持声明顺序。只读取显式引用的场景变量，旧启动参数和 Worker 配置互不影响。文件入口只支持离线模式登录。
- `server.address` 必填，包含端口，IPv6 地址用方括号。协议默认 763，可填稳定清单中的协议号或游戏版本字符串，范围是 Java 1.7.2 至 26.4.1，协议号不连续。游戏版本请加引号，避免 YAML 把它解析成小数。
- 画像默认 `vanilla`。也可选择 `forge`、`fabric` 或 `neoforge`，并提供 `mods` 标识数组和 `channels` 通道数组。画像用于消息协商，不加载真实模组。
- 分组名、场景键、步骤标识以小写字母开头，可含小写字母、数字和短横线，最长 64 个字符。分组名不可重复，步骤标识在场景内唯一。所有组共 1–64 个用户名，不区分大小写查重。每名 Bot 使用同一份 1–100 步的场景。
- 时间单位均为整数毫秒。`run.timeoutMs` 限制整次执行，范围 100–86400000，默认 60000。每步可设 `timeoutMs`，范围 100–3600000。默认命令 10000、等待 `wait` 3600000、其余 30000。总时限优先。

| 步骤 type | 参数与语义 |
| --- | --- |
| `wait_spawn` | 等待服务端首次下发位置 |
| [`wait_response`](responses.md) | 先登记等待，再按需发送请求，匹配当前连接上的响应并提取字段 |
| `wait` | `durationMs` 为 1–3600000，且不能超过步骤超时 |
| `send_command` | `command` 为以 `/` 开头的单行命令，可插入场景变量 |
| `switch_item`、`use_item` | 前者指定 `slot` 为 0–8，后者可指定 `hand` 为 0 或 1，默认主手 0 |
| `move`、`look`、`look_move` | 移动需要 `x/y/z`，转向需要 `yaw/pitch`，组合动作需要两组参数 |
| `move_to` | 指定 `x/y/z`，可选非负 `radius`，省略或填 0 时为 0.6。设置移动目标后继续执行，不等待到达 |
| `attack`、`interact_entity` | 指定正整数 `entityId`。交互可指定 `hand` 为 0 或 1，默认主手 0。1.9 之前不支持副手 |
| `swing`、`respawn`、`close_window` | 无额外参数 |

## 共享画像和步骤

以下组合与控制语法适用于 `mcbot run --help` 列出 `--profile` 和 `--set` 的构建。v0.29.0 只支持上面的基础格式。

把以下内容保存为 `shared.yaml`。公共文件声明 `library: true`，只提供定义，不能单独执行。

```yaml
schemaVersion: 1
library: true
profiles:
  - name: plain
    value: {loader: vanilla}
  - name: modded
    value: {loader: forge, channels: ["demo:events"]}
vars: {slot: 1}
fragments:
  - name: select
    steps:
      - {id: spawn, type: wait_spawn}
      - {id: pick, type: switch_item, slot: "{{slot}}"}
      - {id: settle, type: wait, durationMs: 500}
```

在同一目录保存入口 `scenario.yaml`。第一组使用 Forge 画像，选择槽 5。第二组沿用原版画像，选择槽 2。

```yaml
schemaVersion: 1
include: [shared.yaml]
vars: {slot: 2, version: "1.20.1"}
server: {address: "127.0.0.1:25565", protocol: "{{version}}"}
profile: plain
groups:
  - {name: mod, usernames: [DemoMod], profile: modded, vars: {slot: 5}}
  - {name: plain, usernames: [DemoPlain]}
scenario:
  key: demo
  steps:
    - {id: select-once, use: select}
```

```sh
mcbot validate scenario.yaml --profile plain --set slot=7 --set version=1.21.1
```

- `include` 相对声明它的文件解析，路径使用正斜杠。入口目录是边界，拒绝跨界链接、绝对路径、网络地址和循环引用。含入口最多 32 个文件，合计 1 MiB，文件引用和片段调用各最多 8 层。错误位置中的 `$.include[0]` 指向第一份引用文件。
- 同类定义名必须唯一。预检会核对所有片段的引用，包括尚未调用的片段。`use` 可包含其他片段，每次调用使用独立的步骤标识前缀。每组先独立展开，所有组检查通过才会连接。多层引用可参考[配对示例](https://github.com/wcpe/mcbot/tree/main/cmd/mcbot/testdata/compose)。
- 变量从低到高依次为公共文件（先处理子引用，同级后者优先）、入口、分组、命令行 `--set`。每层最多 64 个变量，名称以英文字母开头，只含字母和数字，最长 32 个字符。命令行只覆盖入口及公共文件已声明的普通变量。`--profile` 指定所有组使用的已命名画像，优先于分组、入口和内置原版默认值。
- 服务器地址和版本使用入口作用域。动作数值字段可用完整占位符，命令文本可嵌入多个变量。只展开一次，展开后重新校验范围。普通变量接受短字符串、数值和布尔值。
- 环境引用写作 `vars: {label: {env: MCBOT_VAR_LABEL}}`。只读取以 `MCBOT_VAR_` 开头且明确声明的环境变量，未设置或为空会报错。环境引用不能被明文覆盖。诊断不回显值和路径。只运行可信文件，命令参数会发给服务器，禁止在模板和命令行中填写账号凭据。

## 控制步骤

将上面入口中的 `scenario` 替换为以下代码即可试用。两个分支都在同一名 Bot 上运行。第一个分支等待 500 毫秒，第二个分支在玩家已出生时执行两轮切槽。两个分支都结束后才开始最后的等待。

```yaml
scenario:
  key: demo
  steps:
    - {id: spawn, type: wait_spawn}
    - id: together
      type: parallel
      limit: 2
      timeoutMs: 3000
      branches:
        - [{id: pause, type: wait, durationMs: 500}]
        - - id: choose
            type: if
            when: {spawned: true}
            then:
              - id: rounds
                type: repeat
                count: 2
                steps:
                  - {id: pick, type: switch_item, slot: "{{slot}}"}
                  - {id: reset, type: switch_item, slot: 0}
    - {id: settle, type: wait, durationMs: 500}
```

| 类型 | 配置和执行规则 |
| --- | --- |
| `sequence` | `steps` 的顺序与顶层相同。可为整段步骤设置统一超时 |
| `parallel` | `branches` 包含 2–8 个步骤数组，`limit` 为 1–4，默认 4。先按声明顺序推进活动分支，再用空位启动排队分支 |
| `if` | 进入时只判断一次 `when`。支持 `spawned`、`dead` 的布尔判断，或 `var` 和 `equals` 的文本相等比较。满足时执行 `then`，否则执行可选的 `else`。两边都在联网前校验 |
| `repeat` | `count` 为 1–32 的整数或完整变量引用。每轮使用新状态，重新判断条件。上一轮完成后按调度时钟推进，避免即时动作连续占用执行线程 |

`parallel` 共享当前 Bot 的调度时钟，同一拍的即时动作按分支顺序串行提交。若一个分支包含 `move_to`，另一个可能同时移动、转向或重生，预检将拒绝该配置。可改用 `sequence` 或将 `limit` 设为 1。多名 Bot 的登录并发由 `run.maxConcurrent` 单独控制。

控制结构最多嵌套 6 层。每名 Bot 最多展开 100 个步骤节点，按较长的条件路径和全部重复轮次计算，最多执行 1024 个步骤。预检会计算所有嵌套分支的峰值，并发上限为 4。步骤标识在同一个步骤数组中唯一，不同分支可以复用标识。

控制步骤的 `timeoutMs` 默认 30000，含排队和重复时间。父步骤超时、首个子步骤失败、外部取消或断线都会终止未完成的子步骤，跳过排队分支及后续步骤。已提交的动作无法撤回。整次执行仍受 `run.timeoutMs` 限制。

`run --json` 的 `steps` 是展开片段后的顶层步骤数。`branches` 按 Bot 序号汇总，每名 Bot 内按结束顺序记录配置位置和结果，结果为 `succeeded`、`failed`、`cancelled` 或 `skipped`。最多返回 1024 项，超出的数量记在 `omitted`。失败时 `at` 指向最先失败的步骤，片段错误同时显示调用和定义位置。完整示例见[控制步骤 JSON](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/testdata/control.json)。

## 分组与屏障

先检查 `mcbot run --help` 是否包含分批连接说明。v0.30.0 的文件入口仍串行登录。把下面的例子保存为 `groups.yaml`，用 `mcbot validate groups.yaml --json` 查看计划，确认测试服地址和版本后执行 `mcbot run groups.yaml --json`。

```yaml
schemaVersion: 1
server: {address: "127.0.0.1:25565", protocol: "1.20.1"}
run: {maxConcurrent: 4, timeoutMs: 20000}
groups:
  - name: red
    usernameTemplate: "{{group}}_{{index}}"
    count: 2
    seed: 42
    batchSize: 1
    batchIntervalMs: 900
    vars: {slot: 2}
  - name: blue
    usernames: [BlueOne, BlueTwo]
    startDelayMs: 300
    batchSize: 1
    batchIntervalMs: 1700
    vars: {slot: 5}
scenario:
  key: teams
  steps:
    - {id: spawn, type: wait_spawn}
    - {id: meet, type: barrier, key: ready, release: {type: all}, timeoutMs: 8000}
    - {id: pick, type: switch_item, slot: "{{slot}}"}
    - {id: settle, type: wait, durationMs: 500}
```

红组计划在第 0 和 900 毫秒启动，蓝组在第 300 和 2000 毫秒启动。两组都使用 `ready`，各自到齐后才切槽。红组无需等蓝组。更多轮次见[双组示例](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/testdata/groups.yaml)。

### 身份与启动时间

- 每组选择 `usernames` 或 `usernameTemplate` 加 `count`。模板必须含一个 `{{index}}`，可使用 `{{group}}`。组内编号从 `startIndex` 开始，默认 1，可填 0–999999。展开后每个名字限 1–16 个英文字母、数字或下划线。所有组共 1–64 人，全局忽略大小写查重。
- 可选的 `seed` 为 0–9007199254740991 的整数。指定时用组名和种子打乱该组的启动顺序，成员身份和序号不变。省略时保留声明顺序。
- 组内第一个批次的偏移为 `startDelayMs`，其后每批增加 `batchIntervalMs`，两者默认 0。`batchSize` 为 1–64，默认 1。按计划偏移从早到晚分配名额，同一偏移按声明组序、组内计划顺序分配。偏移是最早启动时间，名额不足会顺延，网络到达次序可能不同。
- `run.maxConcurrent` 为 1–64，默认 1，覆盖所有组。登录、执行、重入和收尾都占用名额，所有等待都计入总时限。JSON 的 `schedule` 按计划顺序给出 `bot`（全局声明序号，从 1 开始）、`group`、`member`、`batch`（均从 0 开始）和 `offsetMs`，不输出实际玩家名。

### 组内放行

屏障只统计当前进程、当前执行和当前组内已出生并走到此步骤的不同成员。片段调用、步骤位置、并行分支及每层重复轮次分别隔离。放行决定对本轮迟到者有效，下一轮重新计数。

| release 写法 | 放行条件 |
| --- | --- |
| `{type: all}` | 全组到齐 |
| `{type: count, value: 2}` | 至少 2 名组员到达 |
| `{type: percent, value: 60}` | 计划人数乘以 60% 后向上取整，3 人组需 2 人 |

人数与比例可以使用完整变量引用，比例为 1–100 的整数。预检拒绝超过组人数、超过总并发或因固定启动顺序必然占满名额的门槛。动态条件可能使成员错过屏障，请设置 `timeoutMs`，默认 60000 毫秒。每名成员从进入屏障步骤开始计时，整轮采用已到达成员中最早的截止时间。重入不会延长时限，缺席或退出不降低门槛。超时返回 `BARRIER_TIMEOUT`，若总时限先到则返回 `RUN_TIMEOUT`。

### 断线与取消

默认不重连。在组内配置 `reconnectAttempts: 1` 可为每个成员额外尝试一次，最多 3 次。`reconnectDelayMs` 为 1–60000，默认 250。仅可重试的连接故障或首次屏障放行、业务动作提交之前的断线允许重入。新连接使用同一身份，从头进入场景，旧连接的到达记录失效。已放行或发出业务动作后断开会停止运行，避免自动重放。

首个最终失败会取消其他成员，停止后续批次和重入，等待所有已启动成员退出。中断也会关闭正在登录或等待的连接。服务端效果仍需独立观察，退出不会撤销已发送的动作。
