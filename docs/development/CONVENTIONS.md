---
slug: /conventions
sidebar_label: 编码规范
sidebar_position: 2
---

# 编码与协作规范

## 提交信息

- 格式 `<type>(<scope>): <中文描述>`，结尾不加句号；scope 为包名（bot/behavior/entity/orchestrate/metrics/ipc/modsim）
- 正文中文，写为什么改与改动要点；禁止 AI 署名。使用本地已配置的 Git 作者身份，不在文档中填写个人邮箱

## 分包规则

- `bot`：单 bot 生命周期、状态、事件循环与行为原语；封装单个连接的 mcproto 交互。`Bot` 的方法必须留在本包（Go 方法接收者约束），同包文件按职责命名分组
- `entity`：实体追踪理解层（视野内实体位置/类型缓存），独立包；bot 通过类型别名与兼容构造入口消费
- `metrics`：指标采集与 jsonl 输出，零依赖叶子包；bot 保留兼容别名
- `cmd/mcbot`：入口与编排层（CLI / 普通 JSON IPC / JianManager runtime / scenario engine）；`package main` 内按文件分组
- `ipcclient`：普通 JSON IPC 客户端与控制协议类型
- `internal/standalone` 仅包含显式启用的独立构建、安装与消费测试，生产代码不依赖该包
- `internal/release` 是维护者工具，负责发行清单、校验与手动发布，CLI 和 SDK 不依赖该包
- `behavior` / `orchestrate` / `ipc` / `modsim` 暂不拆为独立 Go 包：behavior 方法与 `Bot` 状态强绑定，orchestrate/ipc 与运行时私有状态耦合；后续若拆需先抽接口并单独立项
- 依赖方向单向：entity/metrics ← bot ← cmd/mcbot（以及 e2e/ipcclient 测试入口）；禁止反向与环
- Go 包边界即目录，同包内多文件平铺是惯例；拆包按独立类型/可复用边界，不按文件名机械拆分

## 崩溃隔离纪律（硬规则）

- 单 bot goroutine 必须 recover 隔离：一个 bot 的 panic 不得拖垮进程内其余 bot
- 连接关闭与并发写入的竞态必须显式处理，禁止裸写共享连接

## 性能纪律

- 单 bot 内存/CPU 预算是核心指标：改动须附 per-bot 资源基准（目标压测千级并发）
- 热路径零分配优先；禁止每移动包新建大对象

## 测试纪律

- 行为层测试必须断言服务端可见的真实状态（实体位置/伤害事件），禁止用客户端自报成功替代对端验证
- 压测编排回归必须有真机对比基线数字

## 入库禁令与 PR 工作流

- 纯依赖更新的提交范围例外使用 `deps`。需要向用户交付兼容修订时用 `build(deps)`，内部维护用 `chore(deps)`。详见[依赖升级与回退](dependency-upgrades.md)
- 同 mcproto：过程材料/密钥/绝对路径禁入库；一律 PR + squash + 中文纯文本正文；审查三轮
