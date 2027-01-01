---
slug: /actions
sidebar_label: 动作执行语义
sidebar_position: 2
---

# 动作参数与执行语义

普通 IPC、JianManager Worker 和场景 `bot_op` 使用同一组动作校验与错误分类。公开 Go API 仍然保留，`bot.ActionRequest` 与 `Bot.ExecuteAction` 提供新的共用入口。

## 共用错误分类

| 错误码 | 含义 |
| --- | --- |
| `ACTION_UNSUPPORTED` | 当前入口或运行时没有这个动作 |
| `ACTION_INVALID_ARGUMENT` | 参数范围、坐标、槽位、目标或视角无效 |
| `ACTION_NOT_CONNECTED` | Bot 尚未连接或连接已经关闭 |
| `ACTION_EXECUTION_FAILED` | 参数有效，但协议写入或运行时执行失败 |

普通 IPC 在预检或同步请求失败时通过 `action_error.error_code` 返回错误码，已受理的异步动作通过 `action` 终态事件的 `error_code` 返回。Worker 的 JSON `bot-error`、gRPC 事件和场景结果使用上表中的共用错误码。

协商后的普通 IPC 还会返回 `ACTION_NOT_READY`，表示连接暂时不满足动作条件。例如，重生后要等到服务端重新下发位置才能执行 `move_to`。详见[场景开始前的能力查询](README.md#场景开始前的能力查询)。

## 现有动作对照

| 共用动作 | Go 能力 | 普通 IPC | Worker `run-script` | 场景 `bot_op` | 说明 |
| --- | --- | --- | --- | --- | --- |
| `move` | `SendPosition` | `move` | `move` 继续表示走向目标，保持旧消息语义 | `move` | 旧 IPC 与旧 Worker 的同名动作历史语义不同，继续兼容 |
| `move_to` | `WalkToward` | `move_to` | `move_to` | `move_to` | IPC、Worker 与场景中省略半径或填 0 时使用 0.6，负值返回 `ACTION_INVALID_ARGUMENT`。实际位置由物理循环发送 |
| `look_move` | `SendPositionLook` | `look_move` | 支持带 `pos` 的脚本步骤 | `look_move` | 坐标和俯仰角共用有限值检查 |
| `look` | `Look` | `look` | `look` | `look` | 俯仰角范围为 -90 到 90 |
| `use_item` | `UseHand` | `use_item` | `use_item` | `use_item` | 手为 0 或 1 |
| `use_item_on_block` | `UseItemOnBlock` | 暂无旧命令 | 暂不支持旧 gRPC 字段 | `use_item_on_block` | 方块坐标、方块面和命中点共用校验 |
| `attack` | `Attack` 或 `Engage` | `attack` | `attack` | `attack` | 目标为正数，自动选择目标由 Worker 内部标记保留 |
| `dig` | `DigContext` | `dig` | `dig` | `dig` | 方块坐标为整数，方块面为 0 到 5 |
| `place` | `PlaceBlock` | 暂无旧命令 | `place` | `place` | 方块坐标和方块面共用校验 |
| `interact` | `OpenBlock` | 暂无旧命令 | `interact` | `interact` | 用于方块交互入口 |
| `switch_item` | `SetHeldItem` | `switch_item` | `switch_item` | `held_item` | 快捷栏槽位为 0 到 8 |
| `interact_entity` | `InteractEntity`（主手）或 `ExecuteAction` | `interact_entity` | `interact_entity` | `interact_entity` | 配置实体追踪时拒绝视野外目标。可选 `hand` 默认为 0，协议 107 起支持副手 1 |
| `interact_at` | `InteractAt` | 暂无旧命令 | 暂不支持旧 gRPC 字段 | `interact_at` | 通过 JSON Worker 或场景入口使用 |
| `click_slot` | `ClickWindowSlot` | 暂无旧命令 | `click_slot` | `click_slot` | 旧 gRPC `ScriptStep` 尚未携带窗口字段 |
| `close_window` | `CloseContainer` | `close_window` | `close_window` | `close_window` | 默认使用当前窗口 |
| `respawn` | `Respawn` | `respawn` | `respawn` | `respawn` | 保留服务端死亡状态裁决 |

## 插件消息

普通 IPC v1 的 [`register_channel`、`unregister_channel` 和 `send_payload`](payloads.md) 走动作回执。前两项调用 Go 的 `SetChannelRegistration`，发送调用 `SendPayload`。本地监听用 `subscribe` 和 `unsubscribe` 管理。动作完成只说明本地声明已满足或数据已入队，控制端应单独处理服务端下行。此扩展不改变 Worker 或文件场景的动作集合。

## 消息等待

普通 IPC 的 [消息等待](messages.md) 只观察下行消息，不发起游戏操作。协商后按连接代次和请求标识异步等待，只有成功终态携带匹配正文。文件场景的 [等待响应](../cli/responses.md) 仍沿用其独立的请求关联规则。

## 兼容边界

普通 IPC 的旧字段和命令保持不变。旧 Worker 的 `move` 仍是走向目标，旧 IPC 的 `move` 仍是绝对位置包。新编排统一使用显式的 `move_to`，需要绝对位置包的 Worker 调用可以使用 `bot_op` 的 `move`。

JianManager 当前发布的 gRPC `ScriptStep` 只有 `action`、`message`、`pos`、`durationMs`、`command` 和 `text`。因此窗口、槽位、实体和手等参数已经在 JSON Worker 与场景入口统一，旧消息仍使用原有字段。独立 Bot 的扩展由下述服务提供。

动作执行层不把客户端写入成功当作服务端业务成功。方块变更、实体受击、窗口状态等验收仍以服务端 harness 的观察结果为准。

## 独立 Bot 游戏交互

在 JianManager Worker 的本地 gRPC 通道上增加 `botgame.v1.BotGameService`，无需新增监听地址。与普通 IPC、旧 `run-script` 和压测会话分开。协议源为 JianManager 仓库的 `proto/bot_game.proto`，在该仓库设置 `MCBOT_DIR` 后运行 `scripts/gen-bot-game.sh`，同步本模块 `internal/botgamepb` 生成文件。旧版本会返回 gRPC Unimplemented。

- `Snapshot` 仅查询已连接的独立 Bot。结果含连接标识、世界轮次、生命值和食物的可用性、视角、地形、最近 48 个范围内实体、玩家背包与当前容器，以及最近 32 条接收消息。选中槽只采用服务端下发的值，未知时返回 -1。窗口完整同步后再开放点击。独立 Bot 默认启用物理模拟，保留显式关闭设置。
- `Act` 需要当前连接标识、世界轮次、空闲行为和空闲脚本通道。支持聊天、命令、行走、停止、视角、跳跃、重生、切换和使用物品、点击与关闭窗口、方块和实体交互。点击前核对窗口编号及状态版本。目标超距、攻击玩家或未确认死亡即重生均会被拒绝。
- 回执包含动作名和发送前的消息游标。控制面据此观察后续文本、位置、物品、生命值或窗口变化。消息可能并发到达，业务测试应选择可区分的关键字。受理动作不证明服务端已执行、伤害生效或方块改变。
