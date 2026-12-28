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

使用 `negotiate` 协商版本，协商后可用 `cancel` 取消待处理动作。其余命令包括 `ping`、`spawn`、`chat`、`command`、`move`、`move_to`、`look_move`、`use_item`、`attack`、`dig`、`switch_item`、`behave`、`disconnect` 和 `quit`。动作字段、参数范围和执行错误见[动作执行语义](action-contract.md)。旧字段和原有动作语义保持兼容。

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

连接成功事件包含 `id` 和 `game_protocol`。连接失败事件包含 `error`，可能同时包含 `error_code`。连接断开事件包含 `reason`。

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

协议错误使用 `protocol_error`。当前稳定错误码包括 `ipc_version_unsupported`、`ipc_negotiation_required`、`ipc_version_mismatch` 和 `invalid_json`。动作失败使用 `action_error`，其中 `error_code` 可为 `ACTION_UNSUPPORTED`、`ACTION_INVALID_ARGUMENT`、`ACTION_NOT_CONNECTED`、`ACTION_EXECUTION_FAILED`、`DUPLICATE_REQUEST_ID` 或 `ACTION_REQUEST_ID_REQUIRED`。异步取消还会使用 `ACTION_REQUEST_NOT_FOUND`、`ACTION_CANCELLED`、`ACTION_TIMEOUT` 和 `ACTION_CONNECTION_ENDED`。旧客户端可以继续按事件名称处理。

`quit` 会在关闭前输出 `exiting`，其中 `reason` 为 `quit`。输入管道正常结束时输出 `exiting`，其中 `reason` 为 `eof`。发生输入读取失败时输出 `action_error` 和 `input_error`，然后结束进程。请求标识只表示控制请求的关联关系，不代表服务端业务动作已经成功。

当前版本不会把网络写入成功解释为服务端业务成功，也不会自动重试带副作用的动作。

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
