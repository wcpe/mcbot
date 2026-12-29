---
slug: /cli/responses
sidebar_label: 等待响应与提取字段
sidebar_position: 3
---

# 等待响应与提取字段

如果 `mcbot validate --help` 列出了 `wait_response`，就可以用服务端返回的数据驱动[独立场景](scenarios.md)。先取列表，再按服务端给出的槽位切换物品，最后提交确认值。每个 Bot 单独保存匹配结果。

## 从列表选择一个选项

保存为 `responses.yaml`，在文件所在目录运行 `mcbot validate responses.yaml --json`。校验无需启动服务器。实际运行 `mcbot run responses.yaml --json` 需要已授权的测试服实现下文的示例命令和回复格式。`/example` 是示例插件的命令，普通原版服务器不提供。

```yaml
schemaVersion: 1
server: {address: "127.0.0.1:25565", protocol: "1.20.1"}
profile: {loader: fabric, channels: ["demo:reply"]}
groups: [{name: readers, usernames: [DemoBot]}]
scenario:
  key: response
  steps:
    - {id: spawn, type: wait_spawn}
    - id: list
      type: wait_response
      source: payload
      channel: "demo:reply"
      request: "/example list {{requestId}}"
      timeoutMs: 3000
      match: [{field: status, equals: ready}]
      capture:
        - {name: choice, field: "items[0].id", type: string}
        - {name: slot, field: "items[0].slot", type: integer}
        - {name: enabled, field: ok, type: boolean, default: false}
    - id: select
      type: if
      when: {var: enabled, equals: true}
      then:
        - {id: hotbar, type: switch_item, slot: "{{slot}}"}
        - id: confirm
          type: wait_response
          source: message
          request: "/example choose {{choice}} {{requestId}}"
          timeoutMs: 3000
          capture: [{name: receipt, field: text, type: string}]
        - {id: submit, type: send_command, command: "/example submit {{receipt}}"}
    - {id: settle, type: wait, durationMs: 400}
```

1. Bot 收到出生位置后，先登记 `demo:reply` 的等待，再发送列表命令。运行时为本次请求生成 `{{requestId}}`。服务端应把收到的标识原样填入同名字段。示例用 `list-token` 代替实际标识。
2. 服务端通过 `demo:reply` 发送一份 UTF-8 JSON 对象。匹配 `status` 后，Bot 提取第一项，`ok` 为真时选择槽位 2，并发起下一次请求。

```json
{"requestId":"list-token","status":"ready","ok":true,"items":[{"id":"first","slot":2},{"id":"second","slot":5}]}
```

3. 如果选择命令为 `/example choose first choose-token`，服务端应发送普通系统消息 `choose-token accepted42`。Bot 只提取空格后的 `accepted42`，最终发送 `/example submit accepted42`。

完整的[双 Bot 样例](https://github.com/wcpe/mcbot/blob/main/cmd/mcbot/testdata/responses.yaml)使用组内屏障。服务端应分别核对各玩家的选择、实际槽位和最终提交，避免只根据客户端退出码判断业务是否成功。

## 可等待的事件

| source | 来源 | 允许的字段 |
| --- | --- | --- |
| `payload` | 指定 `channel` 上的插件消息 | `id`、`name`、`text`、`value`、`slot`、`index`、`count`、`ok`、`status`、`result`。可从顶层或 `items[0].id`、`options[1].value` 等固定位置选取 |
| `message` | 普通系统消息，格式为请求标识、一个空格、正文 | `text`。只拼接字面文本及 `extra`，忽略动作栏、翻译键、点击和悬停内容 |
| `block_change` | 服务端广播的方块变化 | 整数 `x`、`y`、`z`、`state` |
| `position` | 服务端位置校正，已解析相对坐标 | 数值 `x`、`y`、`z`、`yaw`、`pitch` |

- `payload` 和 `message` 要求在 `request` 的命令参数中使用一次 `{{requestId}}`。它是本轮专用的标识，不能用配置变量覆盖。通道必须完全一致。插件内容限单份 16 KiB 以内的 UTF-8 JSON 对象，拒绝重复键，列表下标范围为 0–63。这里只支持约定的字段和固定下标，不执行脚本或任意路径表达式。
- `block_change` 和 `position` 要求至少一个 `match` 条件，`request` 可省略。它们按本连接的事件游标和条件匹配，不携带请求标识。只能确认登记后收到了对应变化，无法据此证明某一条命令引发了变化。需要区分多次同类请求时请使用能回传标识的服务器回复。
- 每次等待只取第一条符合条件的事件。`match` 最多 8 条，要求所有字段都与指定的标量相等。类型不同、缺少匹配字段、请求标识不符和格式不合法的插件候选消息都会被忽略。超时或取消即撤销等待，重连创建独立的等待表。重复步骤每轮重新生成标识。
- `timeoutMs` 范围 100–3600000，默认 10000，包括等待出生的时间。只匹配登记后、截止前收到的事件。截止时已经进入匹配流程的事件可以完成解码，迟到的事件不会加入等待。父步骤超时、整次运行超时和取消仍会终止等待。默认不重发请求。显式声明幂等后，可为查询配置[有界重试](failure.md#重试规则)。

## 捕获与绑定

每步 `capture` 最多 8 项，每组最多声明 64 个捕获名。字段类型可选 `string`、`integer`、`number` 或 `boolean`。字符串限 256 个字符，整数限有符号 64 位。整数可作为数值使用。默认严格检查类型，`convert: true` 可将十进制文本转换成数值，将 `true` 或 `false` 文本转换成布尔值，或将数值、布尔值转成文本。不会将小数截断为整数。

字段缺失时可提供同类型的 `default`。显式空值、类型错误或非法结构不会使用默认值。所有字段成功后才会一起写入。捕获名不能与配置变量、其他捕获声明或保留名 `requestId` 重复。

捕获值可供后续 `if` 文本比较、命令参数和动作数值参数使用。命令名、超时时限、循环次数和屏障人数不能来自响应。并行分支不能读取兄弟分支的捕获，全部成功汇合后才可使用。运行时条件分支独有的值只在分支内可用。每轮重复使用本轮新捕获的值。

命令中的捕获值只允许单个非空参数，最长 128 个字符，限字母、数字、下划线、句点、冒号、加号和短横线。实际绑定时重新检查槽位、坐标等动作范围。错误诊断只报告固定错误码和配置位置，不回显请求标识、命令或响应内容。命令会传到服务器，请勿在模板或响应中传递账号凭据。

| 错误码 | 排查位置 |
| --- | --- |
| `CONFIG_INVALID` | 离线预检发现字段、变量作用域、重复声明或请求模板无效 |
| `RESPONSE_TIMEOUT` | 时限内没有匹配响应，检查频道、请求标识和 `match` |
| `RESPONSE_MISSING` | 响应已匹配，必填捕获字段缺失或下标超出实际列表 |
| `RESPONSE_TYPE` | 捕获类型、内容或显式转换不符合要求 |
| `RESPONSE_BINDING` | 捕获值无法安全用于后续请求或动作参数 |
| `DISCONNECTED` | 等待期间连接中断 |
