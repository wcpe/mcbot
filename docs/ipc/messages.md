---
slug: /ipc/messages
sidebar_label: 消息订阅与等待
sidebar_position: 4
---

# 消息订阅与等待

[普通 IPC v1](README.md) 通过标准输入输出传递逐行 JSON。外部控制端可以用 Kotlin、Go 或其他语言直接启动 `mcbot -ipc`。进程 `ready` 和玩家 `spawned` 都不能证明服务端场景已就绪。

先读取 `ready`，协商 v1，再确认 `capabilities.actions` 包含 `wait_message`、`event_stream.categories` 包含 `message`。旧版缺少这些能力时，停止依赖它们的场景或回退到原执行器。旧命令、Worker 和文件场景的 `wait_response` 语义不变。

本页功能从 v0.35.0 起提供，回退到 v0.34.0 时需停用。可从[共享会话样例](v1.md#消息回放约定)核对指令、事件及有序回放。

## 等待先到或后到的消息

示例中插件会主动发送一条就绪通知。客户端不需要发送查询，也不要求插件返回请求标识。`id` 是控制端为该角色分配的标识，`generation` 取自本次 `connected`，`spawn_round` 取自本次 `spawned` 或 `respawned`。以下使用示例值，每行应等上一阶段完成再发送。

```jsonl
{"cmd":"negotiate","ipc_versions":[1],"request_id":"hello"}
{"cmd":"capabilities","game_protocol":767,"required_actions":["wait_message"],"request_id":"preflight"}
{"cmd":"spawn","id":"a","username":"DemoBot","addr":"127.0.0.1:25565","game_protocol":767,"lifecycle_events":true,"request_id":"join"}
{"cmd":"wait_message","id":"a","generation":1,"request_id":"ready-1","after_cursor":0,"spawn_round":1,"message_kind":"system","text":"E2E_READY:demo","literal_only":true,"timeout_ms":10000}
```

换服、重生与重配置会清空旧消息历史并以 `ACTION_WORLD_CHANGED` 结束旧等待。同一连接的游标继续递增。详细边界见[世界和订阅的恢复](reconnect.md)。

消息可以在首次位置确认前到达。IPC 在启动该连接的收包循环前就装好接收路径。位置确认前收到的消息归入即将进入的出生轮次。收到重生包后，下一轮首次定位前的消息也属于新一轮。业务标记和场景名由控制端选择，mcbot 不解释标记含义。

```jsonl
{"event":"action","id":"a","generation":1,"request_id":"ready-1","action":"wait_message","status":"accepted"}
{"event":"action","id":"a","generation":1,"request_id":"ready-1","action":"wait_message","status":"completed","terminal":true,"message":{"cursor":3,"received_at_ms":1700000000123,"spawn_round":1,"kind":"system","packet":"system_chat","text":"E2E_READY:demo","literal":true}}
```

- `text` 完全匹配，`contains` 匹配子串。二选一，区分大小写，匹配串为 1–1024 个 UTF-8 字节。可选 `message_kind` 取 `system`、`chat` 或 `action_bar`。`literal_only: true` 排除翻译键和未知组件。对于就绪信号，优先使用普通系统消息、纯字面内容、完整场景名和当前轮次。
- 必填非空的 `id`、`request_id`，各最多 128 个 UTF-8 字节，还须提供当前连接的正整数 `generation`。同一代次内请求标识不得重复。`spawn_round` 省略或为 0 时允许本代任意轮次。不同等待者可以匹配同一条消息，每个请求只交付第一条匹配和一个终态。
- 消息游标从 1 开始，独立于生命周期 `sequence`。`after_cursor` 是排他起点，传 0 从本代开头查找。`since_ms` 使用客户端接收时的 Unix 毫秒时间，包含起点。两者不可同时设置。均省略时只收登记后的新消息。历史回看和登记在同一临界区完成，先登记再输出 `accepted`。
- 多次等待同名内容时，下一次传入上次成功的 `message.cursor`。只要主动操作之后的结果时，在操作前查询连接级 `capabilities.message_history.cursor` 作为起点。旧连接的游标不能用于新代次。先按角色、代次和请求标识处理终态，再决定是否执行后续动作。
- `timeout_ms` 省略或为 0 时默认 10000 毫秒，最大 86400000。未收到符合条件的消息时停止后续动作。客户端完成等待只说明收到消息，服务端业务验收仍以独立结果文件为准。

## 取消和失败

```json
{"cmd":"cancel","id":"a","generation":1,"request_id":"stop-1","target_request_id":"ready-1"}
```

建议在取消时也携带代次，避免同名角色重连后取消错误请求。旧 `cancel` 省略代次的语义不变。等待与取消同时完成时只有一方取得目标请求的终态。取消命令有自己的受理和终态。

| 结果 | 处理 |
| --- | --- |
| `protocol_error` / `ipc_invalid_field` | 检查条件、起点、标识和时限。请求未受理 |
| `protocol_error` / `ipc_generation_mismatch` | 请求代次已失效。重新取得连接状态，禁止把旧响应作为本轮结果 |
| `failed` / `MESSAGE_CURSOR_INVALID` | 起点超出当前游标，核对连接及游标来源 |
| `failed` / `MESSAGE_CURSOR_EXPIRED` | 已淘汰部分历史，无法保证起点之后的消息完整。不要当作成功。若场景允许，只回看现存窗口可取 `oldest_cursor - 1` |
| `failed` / `MESSAGE_WAIT_LIMIT` | 当前连接已有 32 个待匹配的等待者 |
| `timeout` / `ACTION_TIMEOUT` | 等待超时，释放监听 |
| `cancelled` / `ACTION_CANCELLED` 或 `ACTION_CONNECTION_ENDED` | 用户取消或连接结束，释放监听。断线清空本代历史 |

## 实时订阅与原始组件

下列命令分两次发送。收到订阅确认后读取服务端消息，再取消订阅。

```jsonl
{"cmd":"subscribe","id":"a","generation":1,"request_id":"watch","subscription_id":"feed","category":"message","include_component":true}
{"cmd":"unsubscribe","id":"a","generation":1,"request_id":"stop-feed","subscription_id":"feed"}
```

收到消息的示例如下。

```json
{"event":"message","id":"a","generation":1,"subscription_id":"feed","category":"message","message":{"cursor":4,"received_at_ms":1700000000124,"spawn_round":1,"kind":"system","packet":"system_chat","text":"就绪","literal":true,"component":{"text":"就绪"}}}
```

`subscribed` 之后，服务端实际下发的新消息通过 `event: "message"` 交付，带 `id`、`generation`、`subscription_id`、`category` 和上例所示的 `message` 对象。未订阅时不会主动输出消息事件。发送聊天或命令不会生成本地回显。等待命令独立于订阅，成功时只在动作终态附带命中内容。

- 玩家聊天和代发聊天归类为 `chat`。`system_chat` 按展示标志区分 `system` 与 `action_bar`，专用动作栏也归入 `action_bar`。`packet` 保留包名。消息中不附带聊天签名或发送者标识。
- 正文保留字面顺序，去除样式和已知旧式颜色码。翻译按 `键(参数一, 参数二)` 展开。未知组件只贡献可读的附加文本。空文本保留原样。被过滤或未完整解码的消息不参与等待。
- 原始组件仅向显式选择 `include_component: true` 的消息订阅交付。旧版 JSON 按原结构返回，匿名 NBT 转换成 JSON 值。原始组件可能包含点击、悬停等私人内容，避免写入日志。改变该选项前先取消旧订阅。
- 每个 Bot 的每代连接在内存中最多保留 128 条、合计 256 KiB 的正文，先淘汰最旧项，不保留原始组件。正文、组件各限 64 KiB。超限时省略相应内容并设置 `text_omitted` 或 `component_omitted`，不会使用截断正文匹配。连接级能力查询返回 `message_history` 的游标、条数、等待数和预算，离线查询提供上限。
- 消息按游标排队，不合并。队列超过控制帧数或字节数预算的一半时停止接纳新订阅消息，为控制命令保留空间。`dropped` 随后续消息和取消回执报告该订阅累计未交付量，`exiting.queue.dropped_messages` 汇总全进程。输出拥塞不影响历史登记，消费者可以在保留窗口内按游标等待。

Go SDK 使用 `Bot.OnMessage` 观察 `bot.ReceivedMessage`，若明确需要原始组件，可通过 `Bot.WantMessageComponent` 决定是否提取。回调在收包循环中运行，应快速返回。原有 `OnSystemMessage` 继续只服务于普通字面系统消息。
