---
slug: /ipc/payloads
sidebar_label: 插件消息
sidebar_position: 5
---

# 插件消息

普通 `mcbot -ipc` 能在同一条游戏连接上收发多轮二进制插件消息。控制端通过 stdin 和 stdout 读写 UTF-8 JSON 行，Kotlin 可以直接启动 mcbot。频道里的请求编号、业务内容和成功条件由插件协议定义。

## 探测与操作顺序

先[协商 IPC v1](README.md#ready-与协商)，再检查 `capabilities`。v0.35.0 尚无此扩展。检查 `actions` 中的三个动作、`events` 中的 `payload`、`event_stream.categories` 中的 `payload` 和 `payload_encoding` 的值 `base64`。离线查询只做能力预检，连接后还要检查可用性。

```json
{"cmd":"capabilities","request_id":"check","game_protocol":767,"required_actions":["register_channel","unregister_channel","send_payload"]}
```

使用 `connected` 返回的 `id` 和 `generation`。面向服务端插件时，建议开启 `lifecycle_events` 并等到 `spawned`。以下示例假设 Bot 是 `a`，连接代次为 1。先安装应答频道的本地监听，等 `subscribed` 后再向服务器声明频道。

```json
{"cmd":"subscribe","id":"a","generation":1,"request_id":"s1","subscription_id":"response","category":"payload","channel":"demo:reply"}
{"cmd":"register_channel","id":"a","generation":1,"request_id":"r1","channel":"demo:reply"}
```

注册动作按 `request_id` 返回 `action` 的 `accepted` 和唯一终态。首次注册成功后可以发送请求。先在控制端登记业务等待条件，以便接住早于发送终态的应答。

```json
{"cmd":"send_payload","id":"a","generation":1,"request_id":"tx1","channel":"demo:request","data_base64":"EQD/gAE="}
```

下面是[共享样例](v1.md#插件消息回放约定)中独立游戏对端生成的应答。按 `(id, generation, subscription_id, channel)` 路由，解码后再匹配插件定义的业务关联字段。服务器可以主动发消息，因此下行事件不带 IPC 的 `request_id`。

```json
{"event":"payload","id":"a","generation":1,"subscription_id":"response","category":"payload","channel":"demo:reply","data_base64":"cQEA4/4="}
```

结束时按需释放。`unsubscribe` 只使用连接和订阅标识，等待 `unsubscribed`。`unregister_channel` 用频道名撤销本轮声明，等待 `action` 完成。

```json
{"cmd":"unsubscribe","id":"a","generation":1,"request_id":"s2","subscription_id":"response"}
{"cmd":"unregister_channel","id":"a","generation":1,"request_id":"u1","channel":"demo:reply"}
```

## 状态与边界

- `subscribe` 只安装监听。`register_channel` 只声明愿意接收该频道。两项都生效时才派发对应下行事件，没有历史回放。发送请求可以使用独立频道，无需给上行频道建立订阅或声明。
- 同一连接可用不同订阅标识监听相同或不同频道。相同标识、类别和频道重复订阅只保留一份。复用标识更换频道返回 `subscription_conflict`。重复注册和重复注销使用新的请求标识，状态未变化时省略发包。
- 取消订阅保留声明。注销保留本地监听，重新注册后恢复投递。已入队事件排在取消回执或注销完成之前。默认情况下，重配置清空游戏阶段的声明，完全断开则释放全部订阅。需要跨轮次恢复时，可为声明和订阅分别指定 [`restore: true`](reconnect.md)。
- 三个动作及插件消息的订阅和取消都要求正代次。过期代次返回 `ipc_generation_mismatch`。动作请求标识在本代不可复用。Bot、订阅及插件动作请求标识各限 128 个 UTF-8 字节。缺少必要字段或频道非法返回 `ipc_invalid_field`。
- `channel` 使用显式的 `namespace:path`，只允许小写 ASCII 字母、数字、下划线、点和连字符，路径还允许斜杠。IPC 的 `max_channel_bytes` 为 128。`minecraft:register` 和 `minecraft:unregister` 留给声明操作。服务器或插件可有更低的长度上限。
- `data_base64` 必须使用带填充的标准 Base64，禁止空白、非零填充位和 URL 安全变体。空串表示零字节，缺失字段不会发送。上行 `max_outbound_payload_bytes` 为 32,767 字节，编码后至多 43,692 字符。下行 `max_inbound_payload_bytes` 为 1,048,576 字节，编码后至多 1,398,104 字符。整行还受[帧预算](README.md#事件订阅与流量控制)限制。
- 在命令帧预算内，已受理的错误编码或超长数据以 `ACTION_INVALID_ARGUMENT` 失败。频道集合超限为 `CHANNEL_LIMIT`，配置中为 `ACTION_NOT_READY`。注册、发送、注销按输入顺序完成本地检查及入队，`timeout_ms` 约束准入，无法撤销已入队的包。`completed` 只表示本地完成，业务验收仍读取独立服务端结果文件。
- 插件消息和聊天共享有界输出预算，积压时丢弃新样本。检查事件和取消回执的 `dropped` 以及退出统计 `queue.dropped_payloads`。控制端应持续读流，为应答设置自己的时限，缺帧时先向服务端核实状态。不要记录原始数据、凭据或完整帧。

## Go 与加载器画像

Go 端用 `Bot.SetChannelRegistration(channel, true)` 声明频道，传 `false` 撤销。`Bot.ChannelRegistered` 查询当前 play 阶段的本地声明。`Bot.SendPayload` 发送原始字节。`Bot.OnPayload` 和 `Bot.SubscribePayload` 是 Go 端原始下行钩子，回调应快速返回。普通 IPC 只安装一次观察钩子，按代次维护可取消的本地订阅。

Go SDK 的加载器画像与原版共用 mcproto 的发包、阶段检查和频道记录。普通 IPC 的 `spawn` 仍只支持 `vanilla`，不能从 CLI 画像列表推导 IPC 创建能力。
