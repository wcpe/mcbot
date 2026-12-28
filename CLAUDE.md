# Claude 协作入口

本文件与 [AGENTS.md](AGENTS.md) 共同作为仓库协作入口。开始工作前先阅读 `AGENTS.md` 和 `.claude/rules/` 下与当前任务相关的规则。

## 工作顺序

1. 确认当前分支、工作区和 PR 范围
2. 先读 `docs/CONVENTIONS.md`、测试规则、隐私规则和发行文档
3. 涉及 mcproto 版本时先阅读[依赖升级与回退](docs/dependency-upgrades.md)
4. 代码、测试、行为契约和长期文档在同一个 PR 中保持同步
5. 提交前运行格式、独立构建、全量测试、竞态测试和适用的发行工具测试

## 重要边界

- `mcbot` 是应用层机器人和编排工具，`mcproto` 是底层协议库
- 普通 IPC、Worker、场景动作和发行清单属于公开契约
- 客户端动作完成不能替代 Paper、Folia 或服务端 harness 的业务判定
- 凭据、真实地址、绝对路径和过程性验收材料不得入库
