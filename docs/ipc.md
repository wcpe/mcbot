# 普通 JSON IPC 契约

普通 IPC 通过 `mcbot -ipc` 使用标准输入和标准输出通信。每行必须是一个 UTF-8 JSON 对象。标准输出只承载协议事件，诊断日志写入标准错误。协议不绑定 JianManager，父进程可以用任意语言实现控制端。

## 版本与兼容

当前协议版本是 `v1`，传输名称是 `stdio-json`。

旧客户端可以直接发送原有命令。进程首行仍然是 `ready`，`ping` 仍然得到 `pong`，`quit` 仍然正常结束进程。`ready` 增加的字段可以被旧客户端忽略。

新语义必须先发送 `negotiate`。协商成功后才可以使用 `request_id`、`ipc_version` 和 `game_protocol`。没有版本交集时返回 `protocol_error`，进程仍然允许继续使用旧命令。

## 标识作用域

| 字段 | 作用域 | 说明 |
|---|---|---|
| `id` | Bot | 一个进程内的机器人标识。`spawn`、动作和 `disconnect` 使用它选择 Bot |
| `request_id` | 请求 | 由消费端生成的请求标识。协商、探测和已产生事件的命令会原样带回 |
| `ipc_version` | 控制协议 | 当前是 `1`。它不是 Minecraft 游戏协议号 |
| `game_protocol` | Minecraft 连接 | 例如 `763` 或 `767`。它不是 IPC 版本，也不是 mcbot 应用版本 |
| `application_version` | mcbot 进程 | 来自 mcbot 构建信息，例如 `v0.24.0`、`dev` 或 `module` |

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

现有命令包括 `ping`、`spawn`、`chat`、`command`、`move`、`move_to`、`look_move`、`use_item`、`attack`、`dig`、`switch_item`、`behave`、`disconnect` 和 `quit`。动作字段、参数范围和执行错误见[动作执行语义](action-contract.md)。旧字段和原有动作语义保持兼容。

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

## 错误与退出

协议错误使用 `protocol_error`。当前稳定错误码包括 `ipc_version_unsupported`、`ipc_negotiation_required`、`ipc_version_mismatch` 和 `invalid_json`。动作失败使用 `action_error`，其中 `error_code` 可为 `ACTION_UNSUPPORTED`、`ACTION_INVALID_ARGUMENT`、`ACTION_NOT_CONNECTED` 或 `ACTION_EXECUTION_FAILED`。旧客户端可以继续按事件名称处理。

`quit` 会在关闭前输出 `exiting`，其中 `reason` 为 `quit`。输入管道正常结束时输出 `exiting`，其中 `reason` 为 `eof`。发生输入读取失败时输出 `action_error` 和 `input_error`，然后结束进程。请求标识只表示控制请求的关联关系，不代表服务端业务动作已经成功。

异步动作的请求终态、超时和取消语义由后续控制接口工作定义。当前版本不会把网络写入成功解释为服务端业务成功。

## 最小回放

旧客户端回放：

```text
输入  {"cmd":"ping"}
输入  {"cmd":"quit"}
输出  {"event":"ready",...}
输出  {"event":"pong"}
输出  {"event":"exiting","reason":"quit"}
```

新客户端回放：

```text
输入  {"cmd":"negotiate","request_id":"hello-1","ipc_versions":[1]}
输出  {"event":"negotiated","request_id":"hello-1","ipc_version":1,...}
输入  {"cmd":"ping","request_id":"probe-1","ipc_version":1}
输出  {"event":"pong","request_id":"probe-1"}
```
