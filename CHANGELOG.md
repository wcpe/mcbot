# 变更记录

## Unreleased（未发布）

- 暂无已合并但未发布的变更。

## [v0.25.0](https://github.com/wcpe/mcbot/releases/tag/v0.25.0)（2026-12-27）

- 定义普通 stdin/stdout JSON IPC v1，提供版本协商、请求关联字段、游戏协议字段和明确退出事件，同时保留旧命令兼容。
- 为协商后的普通 IPC 动作增加 accepted、completed、failed、cancelled 和 timeout 生命周期事件，支持超时、取消、断线释放等待者及 Bot 连接代次隔离。completed 只代表本地动作执行完成，不替代服务端 Harness 判定。

## [v0.24.0](https://github.com/wcpe/mcbot/releases/tag/v0.24.0)（2026-12-27）

- 增加真实渠道消费验收，覆盖 GitHub Release、Go module、公共 npm 和可选的 GitHub Packages 或 GHCR。
- 发布后在独立目录核对版本、清单、校验和、来源证明、安装、IPC 和平台程序。

## [v0.23.0](https://github.com/wcpe/mcbot/releases/tag/v0.23.0)（2026-12-27）

- 公共 npm 与 GitHub Packages 统一使用 `@wcpe/mcbot` 一个包名和五个平台版本。
- macOS x64 与 arm64 保留交叉编译和分发，CI 不申请 macOS 运行器。Windows x64 和 Linux 双架构继续在对应系统验收。
- 可信发布只需绑定入口包名，发布前后核对完整版本、下载摘要、来源证明和 `latest`，恢复时只补缺失版本。

## [v0.22.0](https://github.com/wcpe/mcbot/releases/tag/v0.22.0)（2026-12-27）

- 发布时校验 GitHub 来源证明和 CycloneDX 物料，按需启用 GitHub Packages 和 GHCR，以只读任务验证安装与镜像拉取。
- 增加手动公共 npm 可信发布，逐包校验来源、先平台后主包，支持预演、补缺和独立安装验证。

## [v0.21.0](https://github.com/wcpe/mcbot/releases/tag/v0.21.0)（2026-12-27）

- 复用发行清单中的 Linux amd64 和 arm64 程序生成多架构 OCI 归档。CI 按摘要核对程序、版本、IPC、只读挂载和终止信号。GHCR 尚未发布。
- 补充[安装指南](docs/installation.md)，涵盖五个平台的离线校验、固定版本 CLI、Go SDK、PATH 排查、升级、回退与卸载。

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
- 手动发布时，明确要求交付的纯依赖提交 `build(deps):` 参与补丁版本推导，`chore(deps):` 单独出现时跳过。详见[升级与回退流程](docs/dependency-upgrades.md)。

## [v0.17.0](https://github.com/wcpe/mcbot/releases/tag/v0.17.0)（2026-12-25）

- Windows amd64 产物内嵌 mcproto v0.12.0。普通 IPC 使用逐行 JSON，Worker 版本为 0.2.0。
- 直连 CLI 可按游戏版本或协议号连接，支持模组画像参数校验与失败退出码。此版本没有离线版本子命令。
