---
slug: /ipc
sidebar_label: JSON IPC
sidebar_position: 1
---

# 普通 JSON IPC 契约

普通 IPC 通过 `mcbot -ipc` 使用标准输入和标准输出通信。每行必须是一个 UTF-8 JSON 对象。标准输出只承载协议事件，诊断日志写入标准错误。协议不绑定 JianManager，父进程可以用任意语言实现控制端。

## 版本与兼容

从 mcbot v0.25.0 起支持普通 IPC v1，传输名称为 `stdio-json`。先读取 `ready`，根据 `supported_ipc_versions` 决定是否协商。进程版本、控制协议版本和游戏协议号各自独立。

| mcbot 版本 | 探测和退出 | 动作事件 |
| --- | --- | --- |
| v0.24.0 | `ready`、`pong`、进程退出码 0，无 `exiting` | 旧命令，不支持 v1 协商 |
| v0.25.0 | `ready`、`pong`、`exiting`、进程退出码 0 | 协商后可使用请求标识、异步动作与取消 |

旧客户端可以直接发送原有命令。进程首行仍然是 `ready`，`ping` 仍然得到 `pong`，`quit` 仍然正常结束进程。`ready` 增加的字段可以被旧客户端忽略。

新语义必须先发送 `negotiate`。协商成功后才可以使用 `request_id`、`ipc_version` 和 `game_protocol`。没有版本交集时返回 `protocol_error`，进程仍然允许继续使用旧命令。

## 标识作用域

| 字段 | 作用域 | 说明 |
|---|---|---|
| `id` | Bot | 一个进程内的机器人标识。`spawn`、动作和 `disconnect` 使用它选择 Bot |
| `request_id` | 请求 | 由消费端生成的请求标识。协商、探测和已产生事件的命令会原样带回 |
| `ipc_version` | 控制协议 | 当前是 `1`。它不是 Minecraft 游戏协议号 |
| `game_protocol` | Minecraft 连接 | 例如 `763` 或 `767`。它不是 IPC 版本，也不是 mcbot 应用版本 |
| `application_version` | mcbot 进程 | 来自 mcbot 构建信息，例如 `v0.25.0` 或 `dev` |

旧版 `spawn` 的 `protocol` 字段继续接受。新客户端在协商后使用 `game_protocol`，避免把两个版本概念混在一起。

## ready 与协商

进程启动后先输出：

```json
{"event":"ready","transport":"stdio-json","application_version":"dev","supported_ipc_versions":[1]}
```

协商请求：

```json
{"cmd":"negotiate","request_id":"hello-1","ipc_versions":[1]}
```

成功响应：

```json
{"event":"negotiated","request_id":"hello-1","transport":"stdio-json","application_version":"dev","ipc_version":1,"supported_ipc_versions":[1]}
```

没有交集时响应：

```json
{"event":"protocol_error","request_id":"hello-1","error_code":"ipc_version_unsupported","error":"没有可用的 IPC 协议版本","supported_ipc_versions":[1]}
```

## 命令与事件

使用 `negotiate` 协商版本后，可用 `capabilities` 检查动作条件，用 `cancel` 取消待处理动作。原有的 `ping`、`spawn`、`disconnect` 和 `quit` 仍兼容旧客户端。普通 IPC 的动作清单以当前程序的查询结果为准。

### 场景开始前的能力查询

v0.25.0 已支持 IPC v1，但没有 `capabilities` 命令。先确认 `mcbot -h` 的用法中列出了 `capabilities`，再做以下预检。

编排器可以在启动服务器之前检查二进制是否满足场景要求。离线 CLI 仅读取内置协议表，默认使用协议 763。用 `--protocol` 指定协议号或游戏版本，`--require` 接受逗号分隔的普通 IPC 动作名，也可以重复使用。

```sh
mcbot capabilities --protocol 1.21.1 --require switch_item,command --json
```

成功时标准输出为一个 JSON 对象，退出码为 0。协议不受支持、动作未注册或参数无效时退出码为 2，标准输出为空，错误原因写入标准错误。输出失败时退出码为 1。

普通 IPC 先协商 v1，再发送查询。第一条在离线模式预检 767，第二条检查已连接的 `b1` 能否发起动作。

```jsonl
{"cmd":"capabilities","request_id":"caps-1","ipc_version":1,"game_protocol":767,"required_actions":["switch_item","command"]}
{"cmd":"capabilities","request_id":"caps-2","ipc_version":1,"id":"b1","required_actions":["move_to"]}
```

成功时事件名为 `capabilities`，事件中的 `capabilities` 对象与 CLI 的 JSON 使用相同结构。响应保留 `request_id`，连接存在时还带 `id` 和 `generation`。Go 消费端可使用 `ipcclient.Command.RequiredActions` 和 `ipcclient.Event.Capabilities`。

| 字段 | 含义 |
|---|---|
| `application_version`、`transport`、`ipc_version` | 二进制版本、控制通道与控制协议版本 |
| `supported_game_protocols`、`game_protocol`、`game_version`、`protocol_supported` | 内置游戏协议号列表，以及本次选择的协议、对应游戏版本和加载结果 |
| `scope`、`connection_state`、`session_ready` | 查询范围、连接状态和当前连接是否处于可操作的 play 阶段 |
| `actions`、`events` | 当前二进制已注册的普通 IPC 动作和可能发出的事件，按名称排序 |
| `cli_mod_profiles`、`ipc_spawn_profiles` | 直连 CLI 支持原版、Fabric、Forge 和 NeoForge 画像，普通 IPC 的 `spawn` 目前仅支持原版 |
| `worker_features` | 专用 Worker 的能力标识，独立于普通 IPC 动作清单 |

每个动作包含 `name`、`requires_connection`、`supports_async`、`protocol_supported`、`available`。不可用时还会给出 `unavailable_reason`。以下是同一个动作在离线和已就绪连接上的两条示例。

```jsonl
{"name":"switch_item","requires_connection":true,"supports_async":true,"protocol_supported":true,"available":false,"unavailable_reason":"ACTION_NOT_CONNECTED"}
{"name":"switch_item","requires_connection":true,"supports_async":true,"protocol_supported":true,"available":true}
```

- 省略 `id` 时，`scope` 和 `connection_state` 均为 `offline`。预检只检查动作是否注册、所选协议能否支持。所有需要连接的动作此时均为 `available=false`。
- 指定 `id` 时，`scope=connection`。连接存在时采用实际游戏协议，`connection_state=connected`。即使已经进入 play，`move_to` 仍需有效位置、存活且未在追击，`jump` 还需有效位置、存活并落地。重生或切换世界后需重新等待位置。预检时检查这些当前条件。
- 连接不存在或已经断开时，`connection_state=disconnected`，所有动作不可用。未显式指定游戏协议时省略游戏版本和协议号，`protocol_supported=false`，不会沿用旧连接的协议。
- `available` 仅表示当前满足发起动作的条件。参数、实体目标、窗口和服务端权限仍在执行时验证。画像和游戏版本均不能证明服务端插件能力。业务验收以服务端 Harness 的结果文件为准。

`required_actions` 按请求顺序检查，首个不满足的动作触发 `action_error`。响应通过 `required_action_index` 指出失败项，下标从 0 开始。只有已注册的动作才返回 `action` 名称，避免把误填的私有数据写进日志。CLI 以相同顺序合并所有 `--require`，在标准错误中用 `required_actions[下标]` 定位失败项。

未注册或所选协议缺包返回 `ACTION_UNSUPPORTED`，指定的 Bot 未连接返回 `ACTION_NOT_CONNECTED`，连接暂未满足动作条件返回 `ACTION_NOT_READY`。预检不会执行动作。实际提交已注册的异步动作时仍会收到 `accepted` 和一个终态，期间状态变化可能导致执行失败。

未协商、将 `required_actions` 用于其他命令、游戏协议无法加载或与连接不符时，返回 `protocol_error`，对应 `ipc_negotiation_required`、`ipc_invalid_field`、`game_protocol_unsupported` 或 `game_protocol_mismatch`。动作字段和参数范围见[动作执行语义](action-contract.md)。

### 探测与连接

协商后的探测命令可以关联请求：

```json
{"cmd":"ping","request_id":"probe-1","ipc_version":1}
```

响应为：

```json
{"event":"pong","request_id":"probe-1"}
```

协商后的连接命令使用明确的游戏协议字段：

```json
{"cmd":"spawn","request_id":"spawn-1","ipc_version":1,"id":"b1","addr":"127.0.0.1:25565","game_protocol":767,"username":"bot1"}
```

连接成功事件包含 `id`、`game_protocol` 和 `generation`。连接失败事件包含 `error` 和 `error_code`。断线事件沿用创建连接时的 `request_id` 和 `generation`，通过 `reason` 说明原因。主动 `disconnect` 和进程正常收尾不附带断线错误码。

## 异步动作

协商后为动作提供 `request_id` 时，动作会异步执行，旧请求仍保持原来的同步输入和错误事件行为。异步动作支持 `timeout_ms`，范围是 `0..86400000`，零表示不添加 IPC 层截止时间。`dig` 还接受与动作契约一致的 `duration_ms`。

动作会先输出一个非终态的受理事件：

```json
{"event":"action","id":"b1","request_id":"dig-1","action":"dig","status":"accepted","generation":1}
```

完成、失败、取消和超时都会输出同一个 `event` 名称，并且只输出一个 `terminal: true` 终态：

```json
{"event":"action","id":"b1","request_id":"dig-1","action":"dig","status":"completed","terminal":true,"generation":1}
```

稳定状态包括 `accepted`、`completed`、`failed`、`cancelled` 和 `timeout`。`completed` 只表示 mcbot 已完成本地动作执行或网络写入，不代表 Paper、Folia 或插件已经完成业务处理。服务端业务结果仍由服务端 Harness 判定。

取消请求需要新的 `request_id` 和目标请求标识：

```json
{"cmd":"cancel","id":"b1","request_id":"cancel-1","target_request_id":"dig-1","ipc_version":1}
```

目标动作会收到 `status: "cancelled"` 的终态，取消命令本身会收到 `action: "cancel"` 的完成事件，其中也会带回 `target_request_id`。未知或已经结束的目标会让取消命令以 `ACTION_REQUEST_NOT_FOUND` 失败。

同一 Bot 代次内重复使用已经等待或已经结束的 `request_id` 会得到 `DUPLICATE_REQUEST_ID`，不会创建第二个动作。每次 `spawn` 都会产生新的 `generation`。旧连接的迟到完成、取消和超时事件不能完成新连接代次的请求。连接断开会释放该代次的等待者，并以 `ACTION_CONNECTION_ENDED` 终止尚未结束的动作。

## 错误与退出

### 判断影响范围

以下收尾和分类规则适用于当前开发版。对接 v0.26.0 及更早版本时，父进程仍需处理没有错误码的连接事件、`exiting` 后出现的断线事件，以及输入错误后进程返回 0 的情况。

优先按 `event`、`error_code` 和 `request_id` 处理。错误文本只给人阅读。合法 JSON 的其他字段类型有误时仍会带回可解析的字符串请求标识。无法解析整行时可能没有标识。请勿在 Bot 或请求标识里放入地址、账号、令牌等私有信息。

| 事件 | 错误码与处理方式 |
| --- | --- |
| `protocol_error` | `ipc_version_unsupported`、`ipc_negotiation_required`、`ipc_version_mismatch`、`ipc_invalid_field`、`game_protocol_unsupported`、`game_protocol_mismatch`。修正协议或字段，进程继续运行 |
| `connect_failed` | `INVALID_CONFIG`、`DUPLICATE_ID`、`game_protocol_unsupported` 需修正输入。`CONNECT_FAILED` 表示拨号、登录或配置协商失败，`CONNECT_TIMEOUT` 表示超时，`CONNECT_CANCELLED` 表示收尾中取消登录 |
| `disconnected` | `CONNECT_ENDED` 表示连接意外中断。先核实踢出或断线原因，再决定是否重连 |
| `action_error` | `invalid_json` 表示单行格式或字段类型错误。`COMMAND_CANCELLED` 表示进程退出时此命令仍在队列中，尚未执行。动作准入失败见[共用错误分类](action-contract.md#共用错误分类)，另有 `DUPLICATE_REQUEST_ID` 和 `ACTION_REQUEST_ID_REQUIRED`。`fatal: true` 表示需要停止使用该进程 |
| `action` 终态 | 除共用错误码外，可能出现 `ACTION_REQUEST_NOT_FOUND`、`ACTION_CANCELLED`、`ACTION_TIMEOUT` 和 `ACTION_CONNECTION_ENDED`。按请求与连接代次结束等待 |

`fatal` 和 `retryable` 省略时均视为 false。拨号失败、连接超时、`ipc_busy`、`ACTION_NOT_CONNECTED` 和 `ACTION_NOT_READY` 会提示 `retryable: true`。应先等待网络恢复、队列腾出空间、连接完成或动作条件满足，再用新请求标识尝试。超时或断线时动作可能已经发出，自动重放可能造成重复操作。

```jsonl
{"event":"connect_failed","id":"b1","request_id":"spawn-1","game_protocol":767,"error_code":"CONNECT_FAILED","error":"无法连接服务器","retryable":true}
{"event":"action_error","request_id":"move-1","error_code":"invalid_json","error":"命令必须是字段类型正确的 UTF-8 JSON 对象"}
```

### 结束进程

1. 父进程停止发送新命令，发送合法 `quit` 或关闭标准输入，并继续读取标准输出。程序给前序同步命令最多 1 秒完成，随后取消仍在阻塞的登录或同步动作。SIGINT、SIGTERM 直接开始收尾。
2. 程序取消未完成的异步动作，回收各 Bot 的连接与行为。每个已受理动作最多交付一个终态。同一连接的未完成动作先收到 `ACTION_CONNECTION_ENDED`，随后才是 `disconnected`。
3. 标准输出可写时，`exiting` 是最后一行。`reason` 为 `quit`、`eof`、`sigint`、`sigterm` 或 `input_error`。只有 `quit` 可以带回退出命令的请求标识。开始清理后最多等待 3 秒，超时写出 `shutdown_timeout` 并以非零状态结束。

批量发送时应限制在途命令数，尤其要等 `spawn` 应答再向该 Bot 发送操作。输入端最多预读 32 条排队命令。队列满且连续 1 秒无法入队时，后续未入队命令收到 `action_error` 和错误码 `ipc_busy`，直至有空位。这些请求尚未执行，拒绝通知可以先于队列中的响应返回。父进程应按 `request_id` 关联。合法 `quit` 和 EOF 仍会被读取。退出时已入队的探活和校验结果会按序交付，未启动的操作收到 `COMMAND_CANCELLED`。

输入读取失败或单行触及扫描上限时，进程通过带 `fatal: true` 的 `action_error` 报告 `input_error`，随后清理并返回 1。输出管道断开或满载时连拒绝通知也无法在 1 秒内写出，父进程可能收不到最后一行，应同时读取标准错误并等待[进程退出码](../cli/README.md#退出码)。控制进程退出码不代替服务端验收结论。

Go 客户端可并发或重复调用 `Client.Close()`，各调用者获得同一结果。关闭时仍应消费 `Events()`。关闭期间队列已满导致无法交付事件时，`Close` 会报错。超过 5 秒仍不退出时，客户端终止子进程并报告超时。关闭后发送返回 `io.ErrClosedPipe`。

JianManager JSON Worker 的 `bot-error` 通过 `requestId` 和 `errorCode` 关联命令失败。gRPC Worker 保留现有消息类型。连接失败在 Worker 状态中以 `CONNECT_FAILED`、`CONNECT_TIMEOUT` 或 `CONNECT_ENDED` 表达。JSON Worker 通过 EOF 结束，不发送普通 IPC 的 `exiting`。父进程应持续读取输出。如果后续输入无法交给 Worker 处理，且同一次输出持续阻塞超过 1 秒，进程会启动限时清理并返回 1。

## 最小回放

旧客户端连接 v0.25.0 进程时的顺序如下。

```text
输出  {"event":"ready",...}
输入  {"cmd":"ping"}
输出  {"event":"pong"}
输入  {"cmd":"quit"}
输出  {"event":"exiting","reason":"quit"}
```

新客户端回放：

```text
输入  {"cmd":"negotiate","request_id":"hello-1","ipc_versions":[1]}
输出  {"event":"negotiated","request_id":"hello-1","ipc_version":1,...}
输入  {"cmd":"ping","request_id":"probe-1","ipc_version":1}
输出  {"event":"pong","request_id":"probe-1"}
```

协商完成、`b1` 已连接后的异步动作示意如下。

```text
输入  {"cmd":"dig","id":"b1","request_id":"dig-1","ipc_version":1,"duration_ms":100,"timeout_ms":1000}
输出  {"event":"action","request_id":"dig-1","action":"dig","status":"accepted",...}
输出  {"event":"action","request_id":"dig-1","action":"dig","status":"completed","terminal":true,...}
```
