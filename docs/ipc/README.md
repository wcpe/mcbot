---
slug: /ipc
sidebar_label: JSON IPC
sidebar_position: 1
---

# 普通 JSON IPC 契约

普通 IPC 通过 `mcbot -ipc` 使用标准输入和标准输出通信。每行必须是一个 UTF-8 JSON 对象。标准输出只承载协议事件，诊断日志写入标准错误。协议不绑定 JianManager，父进程可以用任意语言实现控制端。

[IPC v1 机器可读契约与会话样例](v1.md)提供可离线加载的命令和事件 Schema、固定版本获取方式与 Kotlin 读取示例。

## 版本与兼容

从 mcbot v0.25.0 起支持普通 IPC v1，传输名称为 `stdio-json`。先读取 `ready`，根据 `supported_ipc_versions` 决定是否协商。进程版本、控制协议版本和游戏协议号各自独立。

| mcbot 版本 | 探测和退出 | 动作事件 |
| --- | --- | --- |
| v0.24.0 | `ready`、`pong`、进程退出码 0，无 `exiting` | 旧命令，不支持 v1 协商 |
| v0.25.0 | `ready`、`pong`、`exiting`、进程退出码 0 | 协商后可使用请求标识、异步动作与取消 |
| v0.34.0 | 每次创建时可选择生命周期事件 | 尚无消息订阅与等待 |
| v0.35.0 | 通过能力查询检查消息扩展 | 支持[消息订阅、历史等待与取消](messages.md) |
| 未发布 | 检查 `inventory` 事件和订阅类别 | 支持[背包与物品查询、增量和全量同步](inventory.md) |
| v0.36.0 | 检查 `payload` 事件和订阅类别 | 支持[频道声明及二进制插件消息](payloads.md) |

旧客户端可以直接发送原有命令。进程首行仍然是 `ready`，`ping` 仍然得到 `pong`，`quit` 仍然正常结束进程。`ready` 增加的字段可以被旧客户端忽略。

新语义必须先发送 `negotiate`。协商成功后才可以使用 `request_id`、`ipc_version` 和 `game_protocol`。没有版本交集时返回 `protocol_error`，进程仍然允许继续使用旧命令。

## 标识作用域

| 字段 | 作用域 | 说明 |
|---|---|---|
| `id` | Bot | 一个进程内的机器人标识。`spawn`、动作和 `disconnect` 使用它选择 Bot |
| `request_id` | 请求 | 由消费端生成。断线沿用创建请求标识，出生和重生事件按连接归属 |
| `ipc_version` | 控制协议 | 当前是 `1`。它不是 Minecraft 游戏协议号 |
| `game_protocol` | Minecraft 连接 | 例如 `763` 或 `767`。它不是 IPC 版本，也不是 mcbot 应用版本 |
| `application_version` | mcbot 进程 | 来自 mcbot 构建信息，例如 `v0.25.0` 或 `dev` |

协商 IPC v1 后，`spawn` 可带 `loader`（默认 `vanilla`）、`mods` 和 `mod_channels` 两个字符串数组。数组各限 256 项，模组 ID 与频道名每项最多 128 字节。只有非原版画像可声明模组与频道。重连沿用原连接参数，其他命令不能修改画像。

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

### Bot 生命周期事件

需要定时离场、断线恢复或跨服监听时，先核对[重连策略与世界轮次](reconnect.md)。

进程首行 `ready` 表示可以发送控制命令，即使还没有创建 Bot 也会收到。`connected` 仍表示已完成登录和必要的配置协商，进入 play 阶段。需要位置的动作请等 `spawned`，需要落地等条件的动作还应查询 `capabilities`。服务端插件是否就绪由对应场景单独判断。

旧脚本无需改动。未协商或只协商 IPC v1 时，`spawn` 默认保留原有事件流。要观察单次连接，先协商 v1 并检查 `capabilities.events` 含 `login`、`spawned` 和 `respawned`，再在该次 `spawn` 中设置 `lifecycle_events: true`。旧程序可能忽略不认识的字段，请勿直接等待其不支持的事件。Go 控制端使用 `ipcclient.Command.LifecycleEvents`。手动重新创建时需再次选择是否启用，显式重连策略在新代次继续开启观察。

```json
{"cmd":"spawn","id":"b1","request_id":"join","username":"DemoBot","addr":"127.0.0.1:25565","game_protocol":767,"lifecycle_events":true}
```

下表列出开启观察后每个连接代次可能收到的事件，按发生顺序排列。

| 事件 | 触发条件 |
|---|---|
| `login` | 已解析登录成功包。协议 764 及以上接下来还需完成配置，此时不能假定能执行玩家动作 |
| `connected` | 登录与配置均完成，可向该连接提交 play 阶段命令 |
| `spawned` | 首次确认服务端下发的有效玩家位置，`spawn_round` 为 1 |
| `respawned` | 重生、同连接切服或重配置后首次确认新的有效位置，`spawn_round` 从 2 递增。普通传送和位置校正不增加轮次 |
| `connect_failed` 或 `disconnected` | 交付连接前失败或交付后断开。每次尝试只产生其中一个终态，带 `terminal: true` |

一次成功进入世界、重生、主动离场的示例如下。

```jsonl
{"event":"login","id":"b1","request_id":"join","game_protocol":767,"generation":1,"sequence":1}
{"event":"connected","id":"b1","request_id":"join","game_protocol":767,"generation":1,"sequence":2}
{"event":"spawned","id":"b1","game_protocol":767,"generation":1,"sequence":3,"spawn_round":1}
{"event":"respawned","id":"b1","game_protocol":767,"generation":1,"sequence":4,"spawn_round":2}
{"event":"disconnected","id":"b1","request_id":"join","game_protocol":767,"generation":1,"sequence":5,"reason":"disconnect","terminal":true}
```

- 登录被拒时只收到 `connect_failed`。登录后配置中断时收到 `login → connect_failed`。进入 play 后、首个有效位置之前断开时收到 `login → connected → disconnected`，没有出生事件。
- 用 `id` 和 `generation` 一起识别一次连接。开始拨号即分配代次，包括之后失败的尝试。参数无效、标识已占用或协议不支持时未拨号，`connect_failed` 通过请求标识关联，不携带代次和序号，也不会终止已有连接。
- `sequence` 只对同一代次的生命周期事件从 1 递增。动作和遥测可穿插，按事件类型分别处理。新的连接代次重新计算 `sequence` 和 `spawn_round`。
- 开启观察时按 Bot 递增代次。默认模式沿用原有进程计数。为限制长期运行的内存占用，进程最多保留 4096 个不超过 128 字节的 Bot 标识的代次记录，预算外的标识沿用进程计数。混用模式或超出预算时，代次可能跳号，不能据此推断漏报。

Go SDK 的 `Bot.OnLogin` 在登录和配置之间同步调用。`Bot.OnSpawnRound` 接收每次确认的出生轮次，`Bot.OnSpawn` 仍只在首次出生时触发。同步回调应快速返回。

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
| `message_history` | 当前消息游标、保留窗口、等待数量与容量。旧进程可能省略，不含消息正文 |
| `event_stream` | 可订阅的 `categories`、双向帧上限、控制队列和订阅数预算。旧版缺少此对象时不要发送订阅命令 |
| `cli_mod_profiles`、`ipc_spawn_profiles` | 协议 393 起直连 CLI 与协商后的普通 IPC 可选原版、Fabric、Forge 和 NeoForge 画像。更早版本仅支持原版 |
| `game_protocol_status`、`game_version_aliases`、`server_java_major` | 稳定状态、共用同一协议的其他正式版本和服务端 Java 主版本 |
| `game_features`、`actions[].wire_packet` | 静态能力与实际使用的协议包名。纯本地或复合操作可能不提供包名 |
| `server_handshake` | 当前连接已观察到的专用询问，取值为 `none`、`forge` 或 `neoforge`。它不表示模组验证成功 |
| `worker_features` | 专用 Worker 的能力标识，独立于普通 IPC 动作清单 |

开发分支的 Go 控制端可调用 `Capabilities.WithServer(feature, provided)`。已确认服务端不提供时传入 `false`，得到 `server_unavailable`。协议本身不支持时优先返回 `unsupported`。服务端表示支持时仍保留 `degraded` 或 `unverified`，旧客户端没有能力表时返回 `unverified`。仅未观察到握手时请直接使用静态能力，不要推断服务端拒绝。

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

### 状态快照与权威变化

协商 v1 后，`state` 查询当前连接的权威状态。`snapshot` 是同一语义的兼容别名。两者都要求 `id`，可带当前 `generation`。连接已经建立但尚未收到服务端有效位置时，仍会返回 `state` 事件，状态为 `not_ready`。

```jsonl
{"cmd":"state","id":"b1","request_id":"state-1","generation":1}
{"event":"state","id":"b1","request_id":"state-1","generation":1,"state":{"status":"not_ready","ready":false,"state_sequence":1,"world_sequence":0,"pose_sequence":0,"block_sequence":0,"spawn_round":0,"dimension":"minecraft:overworld"},"state_sequence":1,"spawn_round":0}
```

`state` 对象中的 `position`、`health`、`food`、`dimension` 和 `on_ground` 在服务端尚未提供时会省略。省略字段代表未知，不能按零值解释。`status` 依次使用 `not_ready`、`ready` 和重生等待期间的 `respawning`。`state_sequence` 在当前连接代次内单调递增，`world_sequence` 表示已确认的世界轮次，`pose_sequence` 只在收到服务端位置校正后递增。

也可以订阅 `state` 类别，得到同一快照结构的有界、可合并变化事件。

```jsonl
{"cmd":"subscribe","id":"b1","generation":1,"request_id":"state-sub","subscription_id":"state","category":"state"}
{"event":"subscribed","id":"b1","generation":1,"request_id":"state-sub","subscription_id":"state","category":"state"}
{"event":"telemetry","id":"b1","generation":1,"subscription_id":"state","category":"state","state":{"status":"ready","ready":true,"position":{"x":2.5,"y":65,"z":-3,"yaw":0,"pitch":0},"state_sequence":2,"world_sequence":1,"pose_sequence":1,"block_sequence":0,"spawn_round":1},"state_sequence":2,"spawn_round":1}
```

已有 `position_correction` 订阅继续可用。它只报告服务端确认的位置校正，不报告本地运动推算，并额外带上对应的 `state_sequence` 和 `spawn_round`。普通重生开始时，尚未确认的新轮次快照使用 `status: "respawning"` 和 `spawn_round: 0`。旧轮次仍在待发送队列中的位置样本会被移除。状态订阅和位置订阅都按每份订阅保留一个待发送样本，慢消费端不会阻塞收包循环。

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

## 事件订阅与流量控制

订阅适用于协商后的普通 IPC v1。先通过 `capabilities` 核对 `event_stream.categories`，再选取 `connected` 的 `id` 和 `generation`。v0.27.0 及更早版本没有此能力。控制回应、动作终态和连接事件始终独立交付。没有订阅时不输出遥测。

### 创建和取消订阅

假设 `b1` 的连接代次是 1。下面两条命令分别订阅方块变化和位置校正。

```jsonl
{"cmd":"subscribe","id":"b1","generation":1,"request_id":"s1","subscription_id":"blocks","category":"block_change"}
{"cmd":"subscribe","id":"b1","generation":1,"request_id":"s2","subscription_id":"pose","category":"position_correction"}
```

`request_id` 关联本次控制命令，`subscription_id` 持续标识订阅。两者与 `id` 均须非空。订阅时 `id` 和 `subscription_id` 各自最多 128 个 UTF-8 字节。背包和插件消息的订阅和取消必须提供正代次，其他类别省略 `generation` 或填 0 会选择当前连接。建议始终提供代次，防止重连后误取消同名订阅。

```jsonl
{"event":"subscribed","id":"b1","generation":1,"request_id":"s1","subscription_id":"blocks","category":"block_change"}
{"event":"subscribed","id":"b1","generation":1,"request_id":"s2","subscription_id":"pose","category":"position_correction"}
{"event":"telemetry","id":"b1","generation":1,"subscription_id":"blocks","category":"block_change","block":{"x":2,"y":65,"z":3,"state_id":13}}
{"event":"telemetry","id":"b1","generation":1,"subscription_id":"pose","category":"position_correction","position":{"x":2.5,"y":65,"z":-3,"yaw":0,"pitch":0}}
```

- `block_change` 给出绝对方块坐标和对应游戏版本的状态编号。服务端可能在区块首次发送时已经包含某次变化。订阅没有历史回放，验收增量广播前应先确认服务端已下发目标区块。
- `position_correction` 只报告收到并确认的服务端位置校正，已解析相对坐标。不会逐帧输出本地运动推算。
- `message` 交付聊天、系统消息和动作栏，原始组件按需选择。需要接收登记之前的消息时，使用[带起点的等待](messages.md#等待先到或后到的消息)。
- `inventory` 交付[槽位、光标与快捷栏变化](inventory.md)，可通过 `inventory` 和 `inventory_slot` 查询当前读数。
- `payload` 按频道交付[二进制插件消息](payloads.md)。先创建本地订阅，再声明该应答频道。取消订阅和注销频道相互独立。
- 相同连接、标识、类别、频道和组件选项重复订阅会再确认一次，仍只保留一份订阅。不同订阅标识可以监听同一类别。每个连接最多 8 份，全进程最多 4096 份。

取消时只指定订阅标识和连接，不传 `category`。

```json
{"cmd":"unsubscribe","id":"b1","generation":1,"request_id":"u1","subscription_id":"blocks"}
```

```json
{"event":"unsubscribed","id":"b1","generation":1,"request_id":"u1","subscription_id":"blocks","category":"block_change"}
```

收到 `unsubscribed` 后该订阅不会再交付样本。已经入队的消息按顺序排在回执前。方块和位置遥测已开始写出的样本排在回执前，尚在队列中的会被移除。断线释放此代次全部订阅，重连后需要重新订阅。未连接时返回 `action_error` 和 `ACTION_NOT_CONNECTED`。以下错误通过 `protocol_error` 返回。

| 错误码 | 处理方式 |
| --- | --- |
| `ipc_invalid_field` | 核对命令、类别、标识及其长度 |
| `ipc_generation_mismatch` | 重新确认当前连接代次 |
| `subscription_conflict` | 同名订阅已用于其他类别、频道或组件选项，换标识或先取消 |
| `subscription_not_found` | 当前连接没有该订阅，检查是否已取消或重连 |
| `subscription_limit` | 先释放不再使用的订阅 |

### 帧与队列预算

| 方向或队列 | 上限 | 计量方式 |
| --- | --- | --- |
| stdin 命令 | 1 MiB | JSON 的 UTF-8 字节数 |
| stdout 事件 | 2 MiB | JSON 转义后的 UTF-8 字节数 |
| 进程控制输出 | 128 帧且合计不超过 4 MiB | 已编码的待发帧，包含每行的 LF |
| 进程遥测 | 每份订阅 1 个待发样本 | 仅存固定字段，在写出时编码 |
| Go 客户端 `Events()` | 256 帧且合计不超过 8 MiB | 尚未取出的事件按原始 JSON 长度计 |

单帧恰好等于上限时可读。空白计入长度，LF 或 CRLF 行尾除外。最后一条命令也可以由 EOF 结束。队列预算不包含正在编解码或写入的帧、系统管道、Go 对象和消费端已取出的数据。

插件消息的 `data_base64` 使用标准带填充 Base64，`n` 个原始字节需 `4 × ceil(n / 3)` 个文本字节。先编码空字段测得整条 JSON 的长度 `h`，再按 `3 × floor((帧上限 - h) / 4)` 计算可容纳的最大原始字节数，并与[插件消息上限](payloads.md#状态与边界)取较小值。1 MiB 原始数据展开为 1,398,104 字节，保留原文和一份编码结果至少需要 2,446,680 字节，另计信封、分配器和临时副本。

消息事件按顺序进入控制队列，最多使用一半的帧数和字节预算，不合并正文。控制队列优先于方块和位置遥测写出。同一遥测订阅短时间积压多个样本时，仅保留最新一个，即使方块坐标不同也会合并。`telemetry.coalesced` 与取消回执中的 `coalesced` 为该订阅累计替换次数，省略表示 0。需要完整变更历史时应使用服务端记录。协商后的 `exiting.queue` 汇总退出帧入队前的统计。

| 字段 | 含义 |
| --- | --- |
| `peak_control_frames`、`peak_control_bytes` | 待发控制帧数、总字节数各自的峰值 |
| `peak_telemetry` | 同时有待发样本的订阅数峰值 |
| `coalesced`、`discarded` | 全进程被新值替换的样本数、因取消或断线移除的待发样本数 |
| `dropped_messages` | 输出拥塞未交付的订阅消息份数，零时省略。每份消息订阅的累计值见 `dropped` |
| `dropped_inventory` | 同一预算内未交付的背包更新份数，零时省略。出现丢弃时重新查询快照 |
| `dropped_payloads` | 同一预算内未交付的插件消息份数，零时省略。每份插件消息订阅的累计值见 `dropped` |

## 异步动作

协商后为动作提供 `request_id` 时，使用受理和终态回执，旧请求仍保持原来的同步输入和错误事件行为。插件消息的三个动作按输入顺序完成本地入队，其他动作可并发执行。`timeout_ms` 范围是 `0..86400000`，零表示不添加 IPC 层截止时间，`wait_message` 例外，零或省略都使用 10000 毫秒。`dig` 还接受与动作契约一致的 `duration_ms`。

等待受理回执进入控制队列的时间也计入 `timeout_ms`。入队时已经超时的动作会按顺序报告受理和超时，不会再启动执行。受理回执无法入队导致进程收尾时，也不会启动该动作。

动作会先输出一个非终态的受理事件：

```json
{"event":"action","id":"b1","request_id":"dig-1","action":"dig","status":"accepted","generation":1}
```

完成、失败、取消和超时都会输出同一个 `event` 名称，并且只输出一个 `terminal: true` 终态：

```json
{"event":"action","id":"b1","request_id":"dig-1","action":"dig","status":"completed","terminal":true,"generation":1}
```

稳定状态包括 `accepted`、`completed`、`failed`、`cancelled` 和 `timeout`。`completed` 只表示 mcbot 已完成本地动作执行或网络写入，不代表 Paper、Folia 或插件已经完成业务处理。服务端业务结果仍由服务端 Harness 判定。

取消请求可带 `generation` 以拒绝对旧连接的操作。需要新的 `request_id` 和目标请求标识：

```json
{"cmd":"cancel","id":"b1","request_id":"cancel-1","target_request_id":"dig-1","ipc_version":1}
```

目标动作会收到 `status: "cancelled"` 的终态，取消命令本身会收到 `action: "cancel"` 的完成事件，其中也会带回 `target_request_id`。未知或已经结束的目标会让取消命令以 `ACTION_REQUEST_NOT_FOUND` 失败。

同一 Bot 代次内重复使用已经等待或已经结束的 `request_id` 会得到 `DUPLICATE_REQUEST_ID`，不会创建第二个动作。每次通过预检开始连接时都会分配新的 `generation`。旧连接的迟到完成、取消和超时事件不能完成新连接代次的请求。连接断开会释放该代次的等待者，并以 `ACTION_CONNECTION_ENDED` 终止尚未结束的动作。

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
2. 程序取消未完成的异步动作，回收各 Bot 的连接与行为。每个已受理动作最多交付一个终态。切换行为会取消被替换的 `behave` 请求。进程关闭时取消重连任务并等待回收。同一连接的未完成动作先收到 `ACTION_CONNECTION_ENDED`，随后才是 `disconnected`。
3. 标准输出可写时，`exiting` 是最后一行。`reason` 为 `quit`、`eof`、`sigint`、`sigterm` 或 `input_error`。只有 `quit` 可以带回退出命令的请求标识。开始清理后最多等待 3 秒，超时写出 `shutdown_timeout` 并以非零状态结束。

批量发送时应限制在途命令数，尤其要等 `spawn` 应答再向该 Bot 发送操作。输入端最多预读 32 条排队命令。队列满且连续 1 秒无法入队时，后续未入队命令收到 `action_error` 和错误码 `ipc_busy`，直至有空位。这些请求尚未执行，拒绝通知可以先于队列中的响应返回。父进程应按 `request_id` 关联。合法 `quit` 和 EOF 仍会被读取。退出时已入队的探活和校验结果会按序交付，未启动的操作收到 `COMMAND_CANCELLED`。

输入读取失败或单行超过上限时，进程通过带 `fatal: true` 的 `action_error` 报告 `input_error`，超长命令还带 `reason: "frame_too_large"`。随后清理并返回 1。控制帧等待空位超过 1 秒、单次写入超过 1 秒、事件编码超长和管道写入失败分别在标准错误报告 `output_overflow`、`output_timeout`、`output_frame_too_large`、`output_error`。这些错误会使进程清理并返回 1，父进程可能收不到完整终态或最后一行。应同时读取标准错误并核对[进程退出码](../cli/README.md#退出码)，未确认的动作需要从服务端查证。

Go 客户端用 `SendCommand` 或 `Send` 发送超限命令时，本地返回 `ipcclient.ErrFrameTooLarge`，管道仍可继续使用。自管子进程可用 `ipcclient.NewEventScanner` 读取大事件并检查 `Err()`。

`Client.Close()` 支持并发和重复调用，结果相同。使用期间持续读取 `Events()`，事件流结束后也要核对 `Close` 的结果。事件超限或格式无效会触发收尾，分别可用 `errors.Is` 识别 `ipcclient.ErrFrameTooLarge` 和 `ipcclient.ErrInvalidEvent`。队列满载持续 1 秒或关闭时仍无空间，客户端会停止交付、排空管道并通过 `Close` 报告 `ipcclient.ErrEventQueueFull`。已交付事件仍可读取。超过 5 秒仍不退出时客户端终止子进程并报告超时。关闭后发送返回 `io.ErrClosedPipe`。

JianManager JSON Worker 的 `bot-error` 通过 `requestId` 和 `errorCode` 关联命令失败。gRPC Worker 保留现有消息类型。连接失败在 Worker 状态中以 `CONNECT_FAILED`、`CONNECT_TIMEOUT` 或 `CONNECT_ENDED` 表达。JSON Worker 通过 EOF 结束，不发送普通 IPC 的 `exiting`。父进程应持续读取输出。如果后续输入无法交给 Worker 处理，且同一次输出持续阻塞超过 1 秒，进程会启动限时清理并返回 1。

## 最小回放

从仓库根目录把 [UTF-8 命令样例](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/testdata/ipc-compat.jsonl) 直接送入已安装的 CLI，无需连接游戏服务器。

```sh
mcbot -ipc < cmd/mcbot/testdata/ipc-compat.jsonl
```

预期顺序为 `ready → pong → protocol_error → pong → negotiated → action_error → pong → exiting`。第一次协商故意只报不支持的版本，旧命令仍可用。协商 v1 后，未知动作返回 `ACTION_UNSUPPORTED`，带回 Bot 和请求标识，后续探活仍能成功。

新增可选字段时，接收端应忽略不认识的字段。样例中的 `future_option` 不改变探活语义。已定义字段仍须符合类型和协商限制。省略最后的 `quit` 并关闭输入时，末行的 `reason` 为 `eof`，不会带回退出请求标识。异常退场时按上文核对标准错误和退出码。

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

## 跨语言回归

从仓库根目录运行以下命令。需要 Go 和 Node.js 24，只用 Node.js 内置模块。普通 Go 测试不依赖 Node.js。

```sh
GOWORK=off go run -p=2 ./internal/testrun -- go test -p=2 -mod=readonly -count=1 -tags=ipccompat -timeout=3m -v ./internal/ipccompat
```

Windows PowerShell 先执行 `$env:GOWORK = 'off'`，再运行上面从 `go run` 开始的命令。默认构建一次本机二进制。CI 设置 `MCBOT_TEST_DIST` 为本机发行文件所在目录的绝对路径，直接测试已校验的制品。缺少对应文件时测试失败。当前在 Windows amd64、Linux amd64 和 Linux arm64 任务中执行。

Go 控制端和 [Node.js 控制端](https://github.com/wcpe/mcbot/blob/main/internal/ipccompat/testdata/client.mjs) 使用[同一套公开样例](v1.md#回放格式)。只运行离线契约和 Go 端测试时，在 `./internal/ipccompat` 前加 `-skip TestIPCCompatibility/Node`，无需 Node.js。

| 失败位置 | 排查方法 |
| --- | --- |
| `session` | 按步骤检查协议版本、连接代次和请求标识。旧模式由模拟服务端收到切槽后断开，预期 `CONNECT_ENDED`。重连后检查过期订阅被拒、方块广播、挖掘超时和主动退出。 |
| `lifecycle` | 交错驱动 763 和 767 两个 Bot，核对登录与配置边界、位置确认、重生、取消、重连及同时退出。 |
| `messages` | 核对消息回看、实时订阅、游标与轮次、取消和超时，检查对端收到的实际切槽。 |
| `failure` | 检查登录拒绝和配置中断、非法切槽未发包、未出生即断开及关闭标准输入后的收尾。 |
| `invalid_json` | 错误帧应返回可恢复的 `action_error`，后续探活和退出仍应成功。 |
| `framing` | 核对 UTF-8、错误字段类型、LF 与 CRLF 以及命令上限。 |
| `output_frame_too_large` | 转义后响应超过上限，检查标准错误中的固定分类、退出码 1 和标准输出是否留有半帧。 |

旧模式没有动作回执。发送后立即断开可能丢弃尚未写出的包。需要确认送达时，先等待服务端的观测结果再离场。协商模式的 `completed` 也只表示本地执行完成。上面的回归使用协议 763 和 767 的受控对端，真服业务验收须另行检查服务端 harness 的结果文件。
