---
slug: /ipc/reconnect
sidebar_label: 离场、重连和切服
sidebar_position: 6
---

# 离场、重连和切服

先协商 IPC v1，检查 `capabilities.events` 包含 `reconnect`。未提供重连策略时，断线后不会自动拨号。该扩展只用于普通 IPC。Go 控制端使用 `ipcclient.Command.Reconnect` 和 `ipcclient.ReconnectPolicy`。

## 让角色离场 30 秒

创建时开启生命周期观察，收到首次 `spawned` 后，用实际的 `generation` 发出离场命令。

```jsonl
{"cmd":"spawn","id":"a","username":"Demo","addr":"127.0.0.1:25565","game_protocol":763,"request_id":"join","lifecycle_events":true}
{"cmd":"disconnect","id":"a","generation":1,"request_id":"leave","reconnect":{"delay_ms":30000,"max_attempts":2}}
```

旧动作先以 `ACTION_CONNECTION_ENDED` 取消。等旧连接断开、行为与等待回收后才开始计时。重连复用原用户名、地址、游戏协议、移动频率和 Bot 标识，重新分配连接代次。下面展示首次重试成功时的关键事件，省略登录与连接事件。

```jsonl
{"event":"disconnected","id":"a","request_id":"join","game_protocol":763,"generation":1,"sequence":4,"reason":"disconnect","terminal":true}
{"event":"reconnect","id":"a","request_id":"leave","generation":1,"attempt":1,"status":"waiting","reason":"disconnect"}
{"event":"reconnect","id":"a","request_id":"leave","generation":2,"attempt":1,"status":"connecting"}
{"event":"spawned","id":"a","game_protocol":763,"generation":2,"sequence":3,"spawn_round":1}
{"event":"reconnect","id":"a","request_id":"leave","generation":2,"attempt":1,"status":"completed","reason":"spawned","terminal":true}
```

`delay_ms` 为每轮等待的毫秒数，范围 0 到 86400000，默认 0。`max_attempts` 必填，范围 1 到 10，不含首次创建。重连策略要求非空的 `id` 与 `request_id`，各至多 128 个 UTF-8 字节。主动离场还需要正代次。服务端处理退出有自己的调度时间，业务要求应由服务端核对退出和重新进入的时间戳。

## 意外中断和取消

在创建命令上启用一次自动恢复。启用后该身份在后台拨号，父进程可继续控制其他角色。

```json
{"cmd":"spawn","id":"a","username":"Demo","addr":"127.0.0.1:25565","game_protocol":763,"request_id":"run","lifecycle_events":true,"reconnect":{"delay_ms":2000,"max_attempts":3}}
```

- 拨号失败、超时或网络中断可触发重试。开启生命周期观察时，登录拒绝标记为 `login_rejected`，服务端主动踢出标记为 `server_kick`，意外网络断开标记为 `network_lost`。明确拒绝、踢出、内部异常或恢复声明失败时停止。
- 每次拨号各有一个连接终态。应以事件类型和请求标识区分连接终态与整份策略的唯一 `reconnect` 终态。首次拨号尚未重试时省略 `attempt`。从 `waiting` 到 `connecting` 使用同一尝试序号，后者带新代次。新连接的登录与连接事件使用策略的请求标识。
- 进入 play 后最多等待 30 秒完成首次定位。收到 `spawned` 和 `completed` 后再继续场景。策略到此结束，后续断线不再自动恢复。失败以 `failed` 结束，耗尽返回 `RECONNECT_EXHAUSTED` 和最后一次失败原因。不会重放离场前的动作或行为。
- 用不带策略的 `{"cmd":"disconnect","id":"a","generation":1}` 终止该代连接或取消其等待、拨号与出生等待。使用最近事件的代次，过期代次返回 `ipc_generation_mismatch`。省略代次会停止当前身份。被取消的策略以 `cancelled` 和 `CONNECT_CANCELLED` 结束。退出进程也会取消策略。

## 世界和订阅的恢复边界

| 状态 | 同连接重生或切服 | 重新配置 | 策略重连 |
| --- | --- | --- | --- |
| 连接代次 | 保持 | 保持 | 每次拨号递增 |
| 就绪 | 新位置确认后发一次 `respawned` | 配置期间失效，配置完成后仍需新的权威位置 | 首次定位发 `spawned`，轮次从 1 开始 |
| 实体、窗口、位置 | 失效 | 失效 | 新建 |
| 地形 | 仅已请求死亡重生且维度和种子均匹配时保留 | 清空 | 新建 |
| 动作、行为、消息等待 | 以 `ACTION_WORLD_CHANGED` 取消旧请求 | 同左 | 旧代以 `ACTION_CONNECTION_ENDED` 取消 |
| 消息历史 | 清空旧样本，游标继续递增 | 同左 | 从头计数 |
| 本地订阅 | 保持原监听，不重复挂接 | 保持原监听 | 仅重建 `restore: true` 的订阅 |
| 频道声明 | 普通死亡重生保留，切服重申显式恢复的频道 | 配置结束后重申显式恢复的频道 | 仅重建 `restore: true` 的声明 |

协议给出明确边界时，`respawned.reason` 使用 `transfer`（同连接再次进入世界的登录包）、`death`（已确认同世界死亡重生）或 `reconfiguration`。只有重生包时使用 `respawn`，不能据此断言后端名称。连续过渡包之间没有有效位置时只形成一个新轮次。普通位置校正不产生出生通知。新世界尚未就绪时，动作返回 `ACTION_NOT_READY`。同一连接上的动作请求标识仍不可复用。

以下两项分别控制监听和声明。注销频道或取消订阅会移除对应的恢复意图。手动重新 `spawn` 不继承已结束身份的任何设置。

```jsonl
{"cmd":"subscribe","id":"a","generation":1,"request_id":"watch","subscription_id":"reply","category":"payload","channel":"demo:reply","restore":true}
{"cmd":"register_channel","id":"a","generation":1,"request_id":"declare","channel":"demo:reply","restore":true}
```

频道恢复批量发送声明，不重发业务负载。旧代次的回调和旧轮次的历史不能完成新等待。对端在切服后重新发送相同正文时，控制端应使用业务请求标识区分新旧响应。服务端的实际到达、离场、操作结果仍由测试桩判定。
