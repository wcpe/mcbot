---
slug: /ipc/inventory
sidebar_label: 背包与物品
---

# 背包与物品

先协商普通 IPC v1。用 [capabilities](README.md#场景开始前的能力查询) 检查 `events` 和 `event_stream.categories` 都有 `inventory`。缺少能力时保留原有控制流程。未协商的客户端不会收到额外事件。Worker 与文件场景动作集合保持不变。

## 从查询开始

以下示例使用 `connected` 返回的 `id` 和 `generation`。先订阅，再等待 `subscribed`，最后查询基线。每个命令都要带非空 `request_id` 和正代次。机器人、查询请求和订阅标识各自最多 128 个 UTF-8 字节。

```jsonl
{"cmd":"subscribe","id":"b1","generation":1,"request_id":"watch","subscription_id":"bag","category":"inventory"}
{"cmd":"inventory","id":"b1","generation":1,"request_id":"all"}
{"cmd":"inventory_slot","id":"b1","generation":1,"request_id":"one","window_id":0,"slot":36}
```

`inventory` 读取一个窗口。`inventory_slot` 只读该窗口的一个槽，省略 `slot` 查询第 0 槽。两者均返回带 `request_id` 的 `inventory` 事件。推送带 `subscription_id` 和 `category`。查询只读本地收到的状态，不要求服务端重新发送。

```jsonl
{"event":"inventory","id":"b1","generation":1,"request_id":"one","inventory":{"kind":"snapshot","revision":0,"window_id":0,"active_window_id":0,"complete":false,"cursor":{"status":"unknown"},"slots":[{"slot":36,"item":{"status":"unknown"}}]}}
{"event":"inventory","id":"b1","generation":1,"subscription_id":"bag","category":"inventory","inventory":{"kind":"slot","revision":1,"window_id":0,"active_window_id":0,"complete":false,"state_id":0,"cursor":{"status":"unknown"},"slots":[{"slot":36,"item":{"status":"item","item_id":300,"count":7}}]}}
```

取消后停止推送，仍可查询本代收到的状态。

```json
{"cmd":"unsubscribe","id":"b1","generation":1,"request_id":"stop","subscription_id":"bag"}
```

## 字段和有效范围

| 字段 | 读取方式 |
| --- | --- |
| `window_id`、`active_window_id` | 前者表示这次读写所属的窗口，查询默认 0。后者为当前容器，0 表示没有额外容器。768 起使用完整的非负 VarInt 编号 |
| `complete` | 已有本轮全量同步，单槽查询也报告该窗口的同步状态。未同步时只相信明确出现的槽 |
| `slots` | 按 `slot` 排列，空列表可省略。`items` 替换整个列表，`slot` 只替换一项。窗口 0 的主背包为 9 至 35，快捷栏为 36 至 44，副手为 45 |
| `cursor` | 当前所查窗口的光标物品。独立光标包更新活动窗口。光标物品与槽内物品分开计数 |
| `selected_slot` | 最近一次服务端下发的快捷栏选择，0 至 8，缺省表示未知。对应窗口 0 的 `36 + selected_slot`。发送 `switch_item` 不推算服务端选择 |
| `state_id` | 服务端窗口事务号，可缺省、回绕或重复。旧版光标纠正可推进该号，直接玩家背包更新不推进它 |
| `revision` | 本连接的本地观察序号，从 0 开始，每次接受更新递增，独立于动作和生命周期序号 |

物品 `status` 为 `unknown` 时没有有效读数，`empty` 表示已确认空槽，`item` 携带本协议的数字 `item_id` 和正整数 `count`。编号 0 也可表示下行中的合法数字。程序不查物品名称，陌生数字原样保留。Go 兼容入口收到缺编号或缺数量的非空物品时用 `unknown_item`，仅保留已知数量。IPC 不公开 NBT、组件正文、物品名称或哈希。组件不同的同号物品未必能堆叠。

| `kind` | 如何处理 |
| --- | --- |
| `snapshot` | 当前查询结果。首次同步前玩家窗口提供 46 个未知槽，收到的单槽可提前转为已知 |
| `items` | 服务端全量替换槽位、光标和状态编号。即使状态号较小也应接受。此前的单槽和光标值全部被覆盖 |
| `slot`、`cursor`、`selected` | 分别表示单槽、光标和快捷栏选择。旧版特殊窗口 −2 和新版玩家背包包转换到窗口 0 的菜单编号。旧版 −1 和新版光标包归入活动窗口 |
| `open`、`close` | 开窗使原活动窗口失效，同号重开重新等待同步。窗口 0 的旧内容在打开容器时失效，之后只使用明确发往窗口 0 的更新。不同菜单不按尾部槽位猜测映射。主动关窗入队或收到匹配的关窗包后丢弃该窗口和光标，保留快捷栏选择。迟到的非活动容器包无效 |
| `unknown_component`、`invalid_item` | 未知组件无法确定边界，非法物品或超限列表也不能作为完整内容使用。丢弃各窗口槽位、事务号与光标，保留活动编号和快捷栏选择，等待后续服务端同步 |
| `reset` | 游戏登录、重生或重新配置使窗口、光标和快捷栏选择失效。订阅保留。断线结束整代，重连要重新订阅和查询 |

单槽增量只影响该槽。全量前玩家窗口只接受 0 至 45，容器只接受 0 至 1023，全量后按实际长度检查。负索引、超界和未打开窗口的查询返回 `action_error` 与 `ACTION_INVALID_ARGUMENT`，不会修改读数。负窗口编号、缺少代次或标识返回 `protocol_error` 与 `ipc_invalid_field`。旧代次返回 `ipc_generation_mismatch`，离线返回 `ACTION_NOT_CONNECTED`。

订阅没有历史回放，更新使用[有界输出队列](README.md#帧与队列预算)，不会合并不同槽。按 `id` 和 `generation` 分组，缓存查询期间的推送，忽略已包含在快照中的旧修订。若 `revision` 跳号或订阅累计 `dropped` 增加，重新查询所需窗口。退出统计 `dropped_inventory` 计入所有背包订阅丢弃的份数。断线后丢弃整个缓存。实际交易效果仍由服务端判定。

## Go 调用

为每个连接分别设置 `b.Inventory = bot.NewInventoryTracker()`，连接前按需设置 `b.Inventory.OnChange`。回调同步运行，应尽快返回。`Snapshot(0)` 与 `Lookup(0, 36)` 返回独立摘要和有效性。旧的 `Window`、`Slot`、`Cursor` 和 `Summary` 保留。仅需要摘要时可在连接前设置 `Compact = true`，此时使用 `ItemID` 和 `ItemCount` 获取数字。普通 IPC 控制端用 `ipcclient.Command` 的 `WindowID`、`Slot` 和 `Generation`，从 `ipcclient.Event.Inventory` 读取结果。
