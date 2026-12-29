---
slug: /cli/failure
sidebar_label: 失败处理与执行摘要
sidebar_position: 4
---

# 失败处理与执行摘要

使用 `mcbot run --help` 确认程序支持 `onFailure` 和 `cleanup`。以下选项适用于文件场景，沿用 `schemaVersion: 1`。旧文件默认只执行一次请求，完成后直接关闭连接。

## 查询重试示例

将下面的[示例](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/testdata/failure.yaml)保存为 `failure.yaml`。先运行 `mcbot validate failure.yaml --json`。确认本机测试服支持示例命令后，再运行 `mcbot run failure.yaml --json`。

```yaml
schemaVersion: 1
server: {address: "127.0.0.1:25565", protocol: "1.20.1"}
run: {timeoutMs: 15000, cleanupTimeoutMs: 1000}
groups: [{name: local, usernames: [DemoBot]}]
scenario:
  key: status-check
  steps:
    - {id: spawn, type: wait_spawn}
    - id: query
      type: wait_response
      source: message
      request: "/example status {{requestId}}"
      match: [{field: text, equals: ready}]
      timeoutMs: 1500
      retry: {maxAttempts: 3, backoffMs: 150, idempotent: true}
    - {id: select, type: switch_item, slot: 2}
  onFailure:
    - {id: notify, type: send_command, command: "/example failed"}
  cleanup:
    - {id: reset, type: switch_item, slot: 0}
    - {id: settle, type: wait, durationMs: 200}
```

测试插件需要处理 `/example status`，通过普通系统消息返回本轮请求标识、一个空格和 `ready`。示例只读取状态，可以重复查询。命中后选择槽 2，最后清理回到槽 0。查询最终失败时跳过选择，尝试通知插件并清理。示例插件命令不属于原版游戏。

首次收到位置时，服务端可能仍在准备玩家所在区块。尤其在冷启动的 Folia 上，立即执行命令并退出可能早于插件处理命令。建议先等待服务端确认就绪，只有需要观察短暂效果时才使用固定等待。收尾动作完成只表示客户端完成了发送。

## 重试规则

- 只有 [`wait_response`](responses.md) 支持可选的 `retry`。只在单次响应超时且上层仍有时间时重试。`maxAttempts` 为 2–4，包含第一次。`backoffMs` 为 25–5000，默认 100。每次尝试有自己的 `timeoutMs`，退避也计入父级和整次运行时限。示例三次等待加两次退避的预算为 4800 毫秒，实际耗时还受调度和连接状态影响。
- 有 `request` 时必须显式声明 `idempotent: true`。这表示调用方确认重复执行不会导致重复扣款、发放或其他额外副作用，程序无法验证这个承诺。购买和提交类动作不要声明重试。无请求的原生事件等待可以直接指定重试次数。
- 每次重试先撤销原等待，再登记新的游标。关联请求每次生成新标识。旧响应不能完成新一轮等待。未匹配的数据继续等待。已匹配但缺字段、类型不符、绑定失败、发送失败、断线或取消都不会因 `retry` 重发。预检的 1024 步上限包括重试次数。
- 组内 `reconnectAttempts` 只处理 [首次放行或提交之前的重入](scenarios.md#断线与取消)。已提交的请求不会因断线而重放。

## 失败分支与清理

每名已连接的 Bot 按主场景、失败分支、最终清理的顺序执行。两个可选数组都最多 16 个普通动作，支持配置变量。为了避免清理依赖未产生的值，不支持捕获变量、片段、屏障、控制结构或响应等待。各数组内顺序执行，遇到首个错误停止该数组。

| 情况 | `onFailure` | `cleanup` |
| --- | --- | --- |
| 主场景完成 | 跳过 | 执行一次 |
| 步骤失败、超时或整次运行超时 | 执行一次 | 执行一次 |
| 用户中断或同伴失败导致取消 | 跳过 | 执行一次 |
| 连接不可用 | 无法发送 | 无法发送 |
| 尚未启动的成员 | 跳过 | 跳过 |

首个最终失败会立即停止后续批次并取消其他成员的主场景。各成员独立收尾。`run.cleanupTimeoutMs` 为 100–2000 毫秒，默认 1000。该预算从取消或进入收尾时开始，两段共享，同时配置时失败分支至多占用剩余预算的一半。整次运行时限到达后仍允许使用清理预算。预算耗尽时强制关闭连接，不能依靠重发来补救。无法登录、连接已丢失或进程被强制终止时，客户端不能保证服务器执行清理。

## 控制端如何判断结果

`run --json` 仍输出一份 JSON，保留顶层 `ok`、`code`、`at`、`branches` 和 `schedule`。执行阶段新增 `summary`。预检不通过不会启动 Bot，也没有运行摘要。

| 字段 | 用途 |
| --- | --- |
| `runRef`、`scenarioRef`、`durationMs` | 本次执行标识、场景键摘要和客户端总耗时 |
| `members`、`failedBot` | 按声明序号排列的成员和触发首个最终错误的成员序号。整次超时或外部取消时可能没有单独的失败成员 |
| `bot`、`group`、`groupRef`、`generation` | Bot 序号从 1 开始，组下标从 0 开始。另含组名摘要和最近连接代次 |
| `main`、`onFailure`、`cleanup` | 分别给出 `status` 及失败时的 `code`、`at`。未配置、跳过、无法执行分别为 `not_configured`、`skipped`、`unavailable` |
| `attempts`、`omitted` | 每名成员最近 64 条步骤终态和省略条数。包含阶段、步骤位置、连接代次、尝试序号、耗时和错误码 |
| `requestRef`、`response` | 有关联请求时，服务端可用请求标识的 UTF-8 字节计算 SHA-256，取前 12 字节的小写十六进制用于核对。响应结果为 `matched`、`unconfirmed` 或 `invalid` |
| `serverAssertion` | 固定为 `not_evaluated`。服务端业务判定由独立 harness 提供，客户端不写验收结果文件 |

场景和组的摘要也使用同样的算法。报告不回显用户名、命令、变量值、原始响应和请求标识。不要把敏感信息放入配置键名。

主流程失败时，顶层保留最初的错误原因，清理错误单独记录。主流程成功但清理失败时整次执行返回失败。`FAILURE_TIMEOUT` 和 `CLEANUP_TIMEOUT` 表示对应收尾阶段超时。

控制端应先检查进程退出码，再读取完整 JSON 和 `summary.exitCode`。正常完成返回 0，运行失败返回 1，参数或配置错误返回 2，处理 SIGINT 和 SIGTERM 后分别返回 130 和 143。若输出管道中断、报告缺失或状态不一致，应按执行异常处理。即使客户端正常退出，仍要读取服务端独立判定的业务结果。
