# 变更记录

## Unreleased（未发布）

- 保留四个已有下载文件名，增加 Linux ARM64、版本化平台清单、SHA-256 校验文件及离线核验入口。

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
