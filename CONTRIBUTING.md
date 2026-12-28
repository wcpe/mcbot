# 参与贡献

感谢参与 mcbot。项目是基于 mcproto 的 Minecraft Java 应用层机器人和编排工具，提交需要同时说明客户端行为、控制接口和服务端验收边界。

## 开始之前

- 先阅读 [AGENTS.md](AGENTS.md)、[CLAUDE.md](CLAUDE.md) 和 [.claude/rules/](.claude/rules/)。
- 阅读 [文档索引](docs/README.md)，确认改动属于 CLI、bot、IPC、编排、发行或容器哪个边界。
- 依赖 mcproto 的改动先阅读[依赖升级与回退](docs/dependency-upgrades.md)。
- 安全问题按照 [SECURITY.md](SECURITY.md) 私下报告，不要公开创建 issue。

## 本地检查

Go 代码检查

```bash
gofmt -l .
GOWORK=off go test -count=1 -tags=standalone -timeout=12m -v ./internal/standalone
GOWORK=off go vet -tags=standalone ./...
go test -count=1 -race ./...
```

发行工具改动还要执行

```bash
npm --prefix npm run test:publish
```

需要真实服务器时使用受控的 Paper、Folia 或 mc-testkit 环境。服务端 PASS 或 FAIL 必须来自服务端 harness 结果文件，客户端自报动作完成不能替代服务端判定。日志、截图、指标和发行产物放在 `.tmp/`，不要提交到仓库。

## 代码和接口边界

- bot 负责单 bot 生命周期、状态、动作和连接事件。
- `cmd/mcbot` 负责 CLI、普通 IPC、Worker 和场景编排。
- `mcproto` 负责协议底层，应用层不复制协议编解码实现。
- 普通 IPC、Worker 和场景动作属于公开契约，变更时必须写迁移说明。
- 单 bot panic 必须隔离，连接关闭和并发写入要有明确的生命周期处理。

## 提交和 PR

提交信息使用 `<type>(<scope>): <中文描述>`，例如 `fix(ipc): 保持动作终态只发送一次`。一个 PR 只处理一个主题，PR 需要说明行为影响、mcproto 依赖、平台范围和真实验收结果。

请使用 PR 模板完成自查。合并采用 squash，合并前需要通过 CI、隐私扫描和适用的原生平台检查。文档改动也要检查链接、版本号和渠道说明。

## 依赖、发行和安全

Go 依赖升级需要更新兼容矩阵、变更记录和回退方案。版本发布只从 main 手动运行 release 工作流，npm、GitHub Packages 和 GHCR 需要分别显式启用。不要在 issue、PR 或提交中放入令牌、密码、真实服务器地址和本机绝对路径。
