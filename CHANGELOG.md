# 变更记录

## Unreleased（未发布）

## [v0.38.0](https://github.com/wcpe/mcbot/releases/tag/v0.38.0)（2027-01-02）

- 修复服务端能力包未派发及切换世界后残留飞行标志的问题。截断的能力包和入队失败的飞行切换不再覆盖已有状态。
- 协议 777–779 首次进服时先同步不带坐标的状态，再确认出生位置。修复并发登录时原版服偶发将出生点当作首次移动距离的问题，兼容开启和关闭压缩。
- 修复实体交互的副手参数在普通 IPC、脚本及 Go 动作入口丢失的问题。修复 1.7 协议 5 的物体生成包未读取初速度的问题。
- 默认构建按版本使用类型化实体事件，复用只读协议布局。需整套静态包注册的 SDK 调用方可选 `-tags=fullcodecs`，详见[构建说明](docs/development/dependency-upgrades.md#静态编解码与构建体积)。Worker 的独立游戏交互与普通连接使用同一份实体、库存、世界及消息状态。
- 升级到 [mcproto v0.17.1](docs/development/dependency-upgrades.md)，由协议库将首次移动状态与位置确认一起入队。安装校验拒绝仍携带 v0.17.0 的候选制品。接入 Java 1.7.2 至 26.4.1 的正式版，保留 v0.37.0 的回退依赖。按协议处理登录、早期交易与物品、地面高度、实体移动和动作包，提供 `HasOwnEntityID` 与 `SwapHotbar`。精细碰撞依赖各版本形状数据，其他版本使用区块高度。
- [普通 IPC](docs/ipc/README.md) 的能力查询返回协议别名、Java 主版本及上行包名。协商后可在创建连接时指定加载器画像。修复订阅回调再次订阅时的阻塞和背包快照共享可写数据的问题。
- JianManager 受管模式新增[独立 Bot 游戏交互](docs/ipc/action-contract.md#独立-bot-游戏交互)。支持查询地形、实体、背包、容器和近期消息，校验连接、世界和窗口后执行操作。独立 Bot 默认开启物理模拟，显式关闭配置继续生效。压测场景继续由原有调度器管理。
- 修复切换世界后首个同向输入被去重的问题，让新后端也能收到当前按键状态。

## [v0.26.0 至 v0.37.0 的历史变更](https://github.com/wcpe/mcbot/compare/v0.25.0...v0.37.0)

- mcproto 从 v0.15.0 升至 [v0.16.0](docs/development/dependency-upgrades.md#兼容矩阵)，保留 v0.36.0 和 v0.36.1 的回退依赖校验。普通 IPC v1 新增[背包与物品](docs/ipc/inventory.md)查询和订阅。Go 跟踪器按连接和窗口区分未知槽、空槽、单槽纠正、光标、选中槽与全量重同步。

- 普通 IPC v1 增加[有限重连和离场控制](docs/ipc/reconnect.md)。同身份重连按新连接代次报告出生，支持取消及按需恢复订阅与频道。换服、重生、重配置时取消旧世界的动作和等待，切换行为时结束旧请求。单个连接的回调异常使用固定诊断。

- 减少转服后脚下区块迟到引起的重复下落和位置校正。自由漫游在连续越阶时等待落地稳定，减少同一批位置更新中反复离地的情况，并在下降时避开无法跳出的窄坑。

- 修复跨区块和重生时的悬空、树下折返、斜穿墙角与击退穿墙。识别 Paper 区段补零和流体计数，根据方块实际碰撞面计算落脚与净空。漫游遇到悬崖、低顶或长时间停顿时会调整步伐，保留手动行走和击退。
- 本地主动断开时等待位置确认与回报依次入队，避免丢失最后一次重生通知。
- 受管机器人引擎在连接状态变化后合并上报在线和连接中人数，减少等待下一次定时心跳的延迟。

- 将 mcproto 从 v0.14.0 升至 [v0.15.0](docs/development/dependency-upgrades.md#兼容矩阵)。插件消息按连接阶段校验，重配置后旧发送函数失效。NeoForge 配置应答发送失败时终止当前连接并保留错误原因。普通 IPC v1 与 Worker 0.2.0 保持兼容，消费验收按目标版本核对升级及回退依赖。
- 普通 IPC v1 支持[二进制插件消息](docs/ipc/payloads.md)。按连接管理频道声明、订阅与取消，区分上行入队和独立下行事件。公开双向容量、丢弃计数、Schema 及 Go 和 Node.js 共用的跨版本样例。
- 普通 IPC v1 增加[消息订阅与等待](docs/ipc/messages.md)。聊天、系统消息和动作栏按 Bot 和代次隔离，支持选择原始组件、有界历史回看、超时及取消。Go SDK 提供 `Bot.OnMessage` 回调。为读取多版本文本组件，mcproto 从 v0.13.0 升至[v0.14.0](docs/development/dependency-upgrades.md#兼容矩阵)，Worker 协议仍为 0.2.0。
- 公开[普通 IPC v1 命令与事件 Schema 和共享会话样例](docs/ipc/v1.md)。Go 和 Node.js 共用脱敏输入，核对双 Bot 连接代次、重生、消息历史、订阅、动作终态、取消与退出。修复消费验收时误用旧版 mcproto 依赖判定的问题。
- 普通 IPC v1 可在 `spawn` 中设置 `lifecycle_events: true`，按连接代次观察[登录、首次出生、重生和终态](docs/ipc/README.md#bot-生命周期事件)。默认保留旧事件流。Go SDK 新增 `Bot.OnLogin` 和 `Bot.OnSpawnRound` 回调。
- 文件场景增加[失败分支、有界清理和执行摘要](docs/cli/failure.md)。只有显式配置的响应等待才会在超时后重试，重发请求必须声明幂等。按成员记录主场景、请求和收尾结果，服务端独立判定业务状态。
- [场景响应](docs/cli/responses.md)支持先登记等待再发请求，从系统消息、插件 JSON、方块变化或位置校正提取字段，并绑定到条件和后续动作。Go SDK 增加可选的 `Bot.OnSystemMessage` 回调。
- 增加[本地测试入口](docs/development/test-artifacts.md)，限制 Go 子进程默认并行度，隔离临时文件并按份数、时间和容量轮换报告。独立检查只跑一次全量测试，CLI 测试程序按测试包复用。
- 独立场景支持身份模板、可复现的分批启动、连接并发上限及组内同步屏障。支持在首次放行或业务动作前有限重入，旧配置默认串行。
- 文件场景支持顺序、并行、条件与有界重复。复用场景调度器处理汇合、超时和取消，输出分支结束顺序及来源位置。
- 支持按入口目录引用公共画像和场景片段，分组变量独立展开，支持命令行覆盖及受限环境变量引用。
- 增加[独立场景](docs/cli/scenarios.md)和 `init`、`validate`、`doctor`、`run` 子命令。YAML 和 JSON 共用版本化 Schema、默认值和离线预检，支持 `--json` 输出。
- 修复普通 IPC 和场景 `bot_op` 把 `move_to` 负半径当作默认值的问题。现在与 Go 和 Worker 一致返回 `ACTION_INVALID_ARGUMENT`，省略半径或填 0 时保留原有行为。详见[动作对照](docs/ipc/action-contract.md)。
- 补充[可直接回放的 JSONL 样例](docs/ipc/README.md#最小回放)。在 Windows 和 Linux 的制品检查中用 [Go 和 Node.js](docs/ipc/README.md#跨语言回归) 验证旧模式、协商、动作、订阅和退出。
- 修复 [GHCR 镜像验收](docs/releases/trusted-publishing.md)拉取成功后找不到镜像的问题，拉取和容器检查共用运行器的 Docker 套接字。
- 修复[公共 npm 发布](docs/releases/trusted-publishing.md)等待同步超时的问题。按版本等待标签及归档同步，读取暂时失败时保留已上传内容，避免重复发布。
- 普通 IPC v1 新增[事件订阅与流量控制](docs/ipc/README.md#事件订阅与流量控制)。按连接订阅方块变化或位置校正，遥测积压时合并并计数。命令和事件上限分别为 1 MiB 和 2 MiB，不计行尾。Go 客户端支持大事件，遇到坏帧或持续满载时会主动收尾，调用方应持续读取事件并检查 `Close` 返回值。
- 统一 CLI、普通 IPC 和 Worker 的[错误与退出](docs/ipc/README.md#错误与退出)。普通 IPC 区分命令、连接与进程错误，保留可解析的请求标识并避免回显原始配置。致命输入错误现返回 1。退出时先收尾动作和连接，最后写出 `exiting`。父进程应持续读取到 EOF 并核对退出码。Go 客户端支持并发、重复关闭。
- [文档站](https://mcbot.wcpe.top/) 迁移到 Docusaurus，按功能目录自动生成侧边栏，保留原有页面地址和标题锚点，支持中英文搜索和直达 [mcproto 文档](https://mcproto.wcpe.top/)。
- 增加 `mcbot capabilities` 和普通 IPC v1 能力查询，支持按游戏协议离线预检必需动作，并按 Bot 连接、位置和落地状态报告当前可用性。
- 在 `main` 上恢复历史 GitHub Packages 时，核对原始标签和提交，允许已验证的历史发布身份，并将恢复模式传入包校验步骤。详见[仅恢复历史 GitHub Packages](docs/releases/trusted-publishing.md#仅恢复历史-github-packages)。

## [v0.25.0](https://github.com/wcpe/mcbot/releases/tag/v0.25.0)（2026-12-27）

- 定义普通 stdin/stdout JSON IPC v1，提供版本协商、请求关联字段、游戏协议字段和明确退出事件，同时保留旧命令兼容。
- 为协商后的普通 IPC 动作增加 `accepted` 受理事件和 `completed`、`failed`、`cancelled`、`timeout` 四种终态，支持超时、取消、断线释放等待者及 bot 连接代次隔离。`completed` 只代表本地动作执行完成，业务结果由服务端判定。
- 统一普通 IPC、Worker 脚本与场景 `bot_op` 的共用动作校验和错误分类，补充[动作入口对照表](docs/ipc/action-contract.md)。
- 协议库保持 mcproto v0.13.0，Worker 仍为 0.2.0。可核对[发行摘要](https://github.com/wcpe/mcbot/releases/download/v0.25.0/checksums.txt)。回退到 v0.24.0 时按[旧版退出语义](docs/ipc/README.md#版本与兼容)验收。

## [v0.24.0](https://github.com/wcpe/mcbot/releases/tag/v0.24.0)（2026-12-27）

- 增加真实渠道消费验收，覆盖 GitHub Release、Go module、公共 npm 和可选的 GitHub Packages 或 GHCR。
- 提供 `consume` 工具，可在独立目录检查清单、校验和、安装、IPC 和平台程序。各渠道分别报告结果。

## [v0.23.0](https://github.com/wcpe/mcbot/releases/tag/v0.23.0)（2026-12-27）

- 公共 npm 与 GitHub Packages 统一使用 `@wcpe/mcbot` 一个包名和五个平台版本。旧布局用户请改装正式入口，按[分发指南](docs/releases/distribution.md#npm-cli)更新锁文件。
- macOS x64 与 arm64 保留交叉编译和分发，CI 不申请 macOS 运行器。Windows x64 和 Linux 双架构继续在对应系统验收。
- 可信发布只需绑定入口包名，发布前后核对完整版本、下载摘要、来源证明和 `latest`，恢复时只补缺失版本。

## [v0.22.0](https://github.com/wcpe/mcbot/releases/tag/v0.22.0)（2026-12-27）

- 发布时校验 GitHub 来源证明和 CycloneDX 物料，按需启用 GitHub Packages 和 GHCR，以只读任务验证安装与镜像拉取。
- 增加手动公共 npm 可信发布，逐包校验来源、先平台后主包，支持预演、补缺和独立安装验证。

## [v0.21.0](https://github.com/wcpe/mcbot/releases/tag/v0.21.0)（2026-12-27）

- 复用发行清单中的 Linux amd64 和 arm64 程序生成多架构 OCI 归档。CI 按摘要核对程序、版本、IPC、只读挂载和终止信号。GHCR 尚未发布。
- 补充[安装指南](docs/installation/README.md)，涵盖五个平台的离线校验、固定版本 CLI、Go SDK、PATH 排查、升级、回退与卸载。

## [v0.20.0](https://github.com/wcpe/mcbot/releases/tag/v0.20.0)（2026-12-27）

- 增加 `@wcpe/mcbot` 命令行主包及五个平台可选依赖的离线打包和隔离安装测试。复用发行清单中的二进制，启动前校验本机版本和文件摘要。
- 增加 GitHub Packages 专用 npm 打包目标和项目级注册表模板。双源安装测试覆盖读取权限不足、平台包缺失和混用不同渠道的包。
- 本版发布 Go 模块和五平台原生 CLI。npm 与 GitHub Packages 仅做隔离安装验证，尚未向注册表发布。
- 继续使用 mcproto v0.13.0，普通 IPC 与 Worker 0.2.0 保持兼容，无需迁移。可按[校验和](https://github.com/wcpe/mcbot/releases/download/v0.20.0/checksums.txt)核验文件，回退时固定到 [v0.19.0](https://github.com/wcpe/mcbot/releases/tag/v0.19.0)。

## [v0.19.0](https://github.com/wcpe/mcbot/releases/tag/v0.19.0)（2026-12-26）

- 保留四个已有下载文件名，增加 Linux ARM64、版本化平台清单、SHA-256 校验文件及离线核验入口。
- PR 只读检查覆盖格式、静态检查、独立消费、全量和竞态测试。五个平台分别核对交叉编译和原生版本查询、IPC 启停。
- 手动发布默认预演。全部校验通过后才创建标签和草稿，支持按提交、清单摘要和已有资产恢复。遇到同版内容冲突会停止。

## [v0.18.0](https://github.com/wcpe/mcbot/releases/tag/v0.18.0)（2026-12-26）

- 新增离线版本查询 `mcbot version` 和 `mcbot --version`，支持 `--json`。输出实际协议库版本、目标平台、修订与控制接口。发布构建额外核对注入标签。
- 独立构建检查覆盖 CLI、外部 Go SDK、普通 IPC 和 Worker。开发时仍可使用本地工作区。
- 将直接依赖 mcproto 从 v0.12.0 升至 v0.13.0。公开的 `bot.ValidateModProfile` 继续保留，加载器、通道分隔符与模组标识统一由协议库校验。已有 CLI 画像参数和控制接口保持兼容。
- 增加原版 1.21.1 配置阶段回归，服务端分别核对配置确认和首条游戏阶段消息。继续保留独立读帧的加载器画像测试。
- Forge 画像在游戏阶段会对注册表和配置消息返回 FML3 确认，必要确认发送失败时关闭该连接。模组数据消息保持静默。已有依赖静默行为的探针需更新预期。
- 手动发布时，明确要求交付的纯依赖提交 `build(deps):` 参与补丁版本推导，`chore(deps):` 单独出现时跳过。详见[升级与回退流程](docs/development/dependency-upgrades.md)。

## [v0.17.0](https://github.com/wcpe/mcbot/releases/tag/v0.17.0)（2026-12-25）

- Windows amd64 产物内嵌 mcproto v0.12.0。普通 IPC 使用逐行 JSON，Worker 版本为 0.2.0。
- 直连 CLI 可按游戏版本或协议号连接，支持模组画像参数校验与失败退出码。此版本没有离线版本子命令。

## 早期版本

按 [GitHub Releases](https://github.com/wcpe/mcbot/releases) 的 UTC 发布日期列出各版主要变化。

| 版本 | 日期 | 主要变化 |
| --- | --- | --- |
| [v0.16.2](https://github.com/wcpe/mcbot/releases/tag/v0.16.2) | 2026-12-23 | 修复游走与战斗追击同时写入造成的移动抖动 |
| [v0.16.1](https://github.com/wcpe/mcbot/releases/tag/v0.16.1) | 2026-12-23 | 为 IPC 创建的机器人补齐世界状态，恢复重力和碰撞 |
| [v0.16.0](https://github.com/wcpe/mcbot/releases/tag/v0.16.0) | 2026-12-21 | 增加射程外追击怪物的行为 |
| [v0.15.1](https://github.com/wcpe/mcbot/releases/tag/v0.15.1) | 2026-12-21 | 重生时清空旧维度的实体记录 |
| [v0.15.0](https://github.com/wcpe/mcbot/releases/tag/v0.15.0) | 2026-12-21 | 支持优先选择怪物作为战斗目标 |
| [v0.14.0](https://github.com/wcpe/mcbot/releases/tag/v0.14.0) | 2026-12-21 | 增加跳跃和自动放置角色 |
| [v0.13.0](https://github.com/wcpe/mcbot/releases/tag/v0.13.0) | 2026-12-21 | 普通 IPC 增加 `behave` 角色指令 |
| [v0.12.0](https://github.com/wcpe/mcbot/releases/tag/v0.12.0) | 2026-12-20 | 允许用 `-index-offset` 区分多批玩家序号 |
| [v0.11.0](https://github.com/wcpe/mcbot/releases/tag/v0.11.0) | 2026-12-20 | 支持通过 `-move-hz` 调节移动包频率 |
| [v0.10.1](https://github.com/wcpe/mcbot/releases/tag/v0.10.1) | 2026-12-20 | 修复高度图未覆盖区域的落地状态 |
| [v0.10.0](https://github.com/wcpe/mcbot/releases/tag/v0.10.0) | 2026-12-20 | 增加行为配比、径向散布和挖掘循环 |
| [v0.9.0](https://github.com/wcpe/mcbot/releases/tag/v0.9.0) | 2026-12-20 | 根据高度图处理水平碰撞和沿墙移动 |
| [v0.8.0](https://github.com/wcpe/mcbot/releases/tag/v0.8.0) | 2026-12-20 | 增加背包拖拽、合成、交易和附魔操作 |
| [v0.7.1](https://github.com/wcpe/mcbot/releases/tag/v0.7.1) | 2026-12-20 | 改善停止机器人群后的内存释放 |
| [v0.7.0](https://github.com/wcpe/mcbot/releases/tag/v0.7.0) | 2026-12-20 | 使用静态生成的实体移动消息解码器 |
| [v0.6.0](https://github.com/wcpe/mcbot/releases/tag/v0.6.0) | 2026-12-20 | 增加高度图、重力和落地状态 |
| [v0.5.0](https://github.com/wcpe/mcbot/releases/tag/v0.5.0) | 2026-12-20 | 调整移动状态机、朝向和速度 |
| [v0.4.0](https://github.com/wcpe/mcbot/releases/tag/v0.4.0) | 2026-12-20 | 增加生命状态、容器和战斗行为 |
| [v0.3.3](https://github.com/wcpe/mcbot/releases/tag/v0.3.3) | 2026-12-20 | 等待服务端首次传送后发送移动包 |
| [v0.3.2](https://github.com/wcpe/mcbot/releases/tag/v0.3.2) | 2026-12-20 | 修复 IPC 事件中的无效 UTF-8 字符串 |
| [v0.3.1](https://github.com/wcpe/mcbot/releases/tag/v0.3.1) | 2026-12-20 | 修复连接失败、容量释放和关闭时的记账 |
| [v0.3.0](https://github.com/wcpe/mcbot/releases/tag/v0.3.0) | 2026-12-20 | 增加 Bot Worker gRPC 模式 |
| [v0.2.2](https://github.com/wcpe/mcbot/releases/tag/v0.2.2) | 2026-12-20 | 修复配置哈希、事件序号和迁移上报 |
| [v0.2.1](https://github.com/wcpe/mcbot/releases/tag/v0.2.1) | 2026-12-19 | 对齐 Worker 就绪事件的能力列表 |
| [v0.2.0](https://github.com/wcpe/mcbot/releases/tag/v0.2.0) | 2026-12-19 | 增加 JianManager Worker 兼容模式 |
| [v0.1.2](https://github.com/wcpe/mcbot/releases/tag/v0.1.2) | 2026-12-19 | 调整首次传送后的通道宣告顺序 |
| [v0.1.1](https://github.com/wcpe/mcbot/releases/tag/v0.1.1) | 2026-12-19 | 修正玩家实体识别和 NeoForge 协商 |
| [v0.1.0](https://github.com/wcpe/mcbot/releases/tag/v0.1.0) | 2026-12-19 | 首次公开发行 |
