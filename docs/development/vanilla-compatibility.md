---
slug: /development/vanilla-compatibility
sidebar_label: 原版兼容与验证
---

# 原版兼容与验证

[mcbot v0.38.0](https://github.com/wcpe/mcbot/releases/tag/v0.38.0) 使用 [mcproto v0.17.1](https://github.com/wcpe/mcproto/releases/tag/v0.17.1)。[协议号、补丁别名及 Java 运行时](https://mcproto.wcpe.top/versions)由 mcproto 提供。只接受已登记的 Java 正式版，不用最近协议号替代未知版本。

| 正式版 | 协议范围（稀疏） | 服务端 Java | 主要差异 |
|---|---|---|---|
| 1.7.2–1.8.9 | 4、5、47 | 8 | 旧频道、槽位与位置回报，无副手。4、5 不协商压缩 |
| 1.9–1.12.2 | 107–340 | 8 | 上行手位、交易序号和配方能力随协议变化 |
| 1.13–1.16.5 | 393–754 | 8 | 命名空间、方块状态、区块与生物群系布局变化 |
| 1.17–1.19.4 | 755–762 | 16、17 | 1.18 起有负高度。1.19 起须考虑签名聊天限制 |
| 1.20–1.21.11 | 763–774 | 17、21 | 764 起有配置阶段，766 起协商已知数据包。精细碰撞按可用表选择 |
| 26.1–26.4.1 | 775–779 | 25 | 独立攻击包、带姿态的传送确认和登录选项分版本处理 |

## 如何判断可用

- 用 `mcbot capabilities --protocol 1.7.10 --json` 查询协议支持、降级和未验证项。已连接时还需检查会话就绪、动作手位和实体是否可见。
- 对于开发分支的 `resource_pack` 操作，764 及更早版本只需要应答结果，765 起需要 UUID。该操作发送资源包状态，不负责下载资源。区块接口提供高度与有限的碰撞信息，不提供完整光照或生物群系查询。
- 普通原版离线验收核对登录、适用的配置与传送、至少 30 秒保活、攻击、挖掘、背包同步、双向消息、存档和离场。每个补丁版独立验收。模拟对端用于字段、错误路径和传统加密验证，不能替代真服。
- Paper 和 Folia 的插件结果由 mc-testkit 服务端判定。Worker 通过 JSON 与 gRPC 检查独立机器人操作。外部 JianManager 部署、强制签名聊天、真实账号认证和完整模组握手需另测。加载器画像只表示可发送声明。
- 按[独立消费与回退指南](dependency-upgrades.md)关闭工作区并核对实际模块。使用 `go test -count=1 ./bot -run TestMcbotHandshakeLoginConfigurationKeepaliveEveryStableProtocol` 复核会话，各正式版另用 [原版测试入口](../../e2e/vanilla_real_test.go)连接本地服务端。完整记录由 mcproto 发布工具按 CLI、模块和版本逐项检查。

## 资源回归

在同机、相同参数下对照登录、心跳、动作延迟、单进程 CPU、内存和退出时长。结合 `BenchmarkBotStateFootprintPerBot`、`BenchmarkTrackedMovement`、`TestBotResourceRelease` 和 `TestIPCReclaimsConnections` 检查分配与回收。并发关闭后不得留下订阅、等待或额外终态。端到端延迟应区分服务端负载与客户端开销。
