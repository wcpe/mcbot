# mcbot

基于 [mcproto](https://github.com/wcpe/mcproto) 的 Minecraft 压测机器人与编排工具。单进程数百 bot 并发、拟真移动、mod 客户端模拟、stdin/stdout JSON IPC 外部编排——为服务器性能压测与协议行为验证而生。

[![Release](https://img.shields.io/github/v/release/wcpe/mcbot)](https://github.com/wcpe/mcbot/releases)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

## 特性

- **极致轻量**：实测 per-bot 534.6KB 内存（Paper 1.21.11/774 在线态），300 bot 单核 22% CPU
- **拟真行为**：三态移动状态机（步行/驻留/冲刺）20hz 发包、聊天、挖掘/攻击/容器/物品全动作原语、可选背包/窗口状态模型
- **mod 客户端模拟**：`-modsim forge/fabric/neoforge` 一键画像，自定义 mod 列表与通道宣告，Forge/NeoForge 真机进服验证通过
- **正版验证**：`-auth online` 接入 session join、RSA/AES 登录加密和本地 mock 验证，令牌只从环境变量读取
- **压测编排**：ramp 登录速率控制、分批分片（多机分布式）、登录错峰抖动、metrics jsonl 指标流
- **IPC 模式**：stdin/stdout JSON 行协议，任意语言脚本可远程驱动 bot 群
- **崩溃隔离**：单 bot panic 不拖垮整群——压测数据始终有效

## 安装

预编译二进制（推荐）：从 [Releases](https://github.com/wcpe/mcbot/releases) 下载对应平台产物。

或 Go 源码：

```bash
go install github.com/wcpe/mcbot/cmd/mcbot@latest
```

## 使用

```bash
# 100 个 bot 压测本地服，每秒 6 个登录
mcbot -addr 127.0.0.1:25565 -count 100 -protocol 763 -ramp 6

# 用加载器画像连接普通服务器：按服务器游戏版本选择协议，不需要服务端安装模组
mcbot -addr 127.0.0.1:25565 -protocol 1.20.1 -modsim forge -modchannels test:sync
mcbot -addr 127.0.0.1:25565 -protocol 1.21.1 -modsim neoforge -modchannels test:sync

# 分布式分片：3 机各起一片，合起来是 300 bot 完整群
mcbot -count 300 -shard-count 3 -shard-index 0  # 机器一
mcbot -count 300 -shard-count 3 -shard-index 1  # 机器二
mcbot -count 300 -shard-count 3 -shard-index 2  # 机器三

# 指标采集 + IPC 外部编排
mcbot -metrics metrics.jsonl -ipc

# online-mode，凭据只从环境变量读取
$env:MCBOT_ONLINE_ACCESS_TOKEN = "<access-token>"
$env:MCBOT_ONLINE_SELECTED_PROFILE = "<uuid>"
mcbot -auth online -addr 127.0.0.1:25565 -count 1
```

## 参数一览

| 参数 | 默认 | 说明 |
|---|---|---|
| `-addr` | 127.0.0.1:25565 | 服务器地址 |
| `-count` | 1 | 机器人数量 |
| `-protocol` | 763 | 游戏版本或协议号；1.20.1 = 763，1.21.1 = 767，1.21.2/1.21.3 = 768，1.21.11 = 774 |
| `-auth` | offline | 认证方式，支持 offline/online |
| `-prefix` | bot | 用户名前缀 |
| `-ramp` | 6 | 每秒登录速率 |
| `-move` | true | 拟真移动开关 |
| `-modsim` | | mod 加载器模拟: forge/fabric/neoforge |
| `-mods` | | 模拟安装的 mod 列表（逗号分隔） |
| `-modchannels` | | 额外宣告的自定义通道 |
| `-chat` | 0 | 聊天间隔秒数（0=不聊天） |
| `-metrics` | | 指标 jsonl 输出文件 |
| `-ipc` | false | stdin/stdout JSON IPC 模式 |
| `-shard-index`/`-shard-count` | 0/1 | 分布式分片 |
| `-bench` | false | 资源基准模式 |
| `-jitter` | true | 登录错峰抖动 |

`-modsim` 选择的是客户端画像，不会改变协议号或安装模组。普通 Bukkit/Paper/Folia 不发加载器握手时，三种画像均可在 play 阶段宣告 `minecraft:brand` 和对应通道。763 没有 configuration；764 起 Fabric（配置通道时）和 NeoForge 还会在 configuration 阶段注册通道。仅在收到服务端相应请求时才进行专属协商。`-mods`、`-modchannels` 需配合 `-modsim` 使用。

直连 CLI 接受数字协议号或精确游戏版本，不自动猜测目标版本。参数或画像无效返回退出码 2，连接失败或意外掉线返回 1，正常结束返回 0。

online-mode 使用 `MCBOT_ONLINE_ACCESS_TOKEN` 与 `MCBOT_ONLINE_SELECTED_PROFILE`。
测试环境可以设置 `MCBOT_SESSION_JOIN_ENDPOINT` 指向本地 HTTP mock。JianManager gRPC/IPC 配置使用 `auth: "online"`，凭据仍从同一组环境变量读取。

`attack_until` 优先使用客户端实体快照中的生命值下降、受击动画和死亡状态作为可信证据。外部 `damage`、`kill`、探针信号仍可作为服务端权威增强证据。

## 版本与发布

手动发布（Actions 运行 `release` 工作流；同 mcproto）。合并 PR 不再自动发版；Release 附 linux/amd64 预编译二进制。

## License

[MIT](LICENSE)
