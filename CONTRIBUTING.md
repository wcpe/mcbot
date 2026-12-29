# 参与 mcbot

## 从哪里开始

1. 阅读[行为准则](CODE_OF_CONDUCT.md)，在 [Issues](https://github.com/wcpe/mcbot/issues) 中查找相同问题。需要协商兼容范围时，可先用[问题模板](https://github.com/wcpe/mcbot/issues/new/choose)描述场景和验收方式。安全问题请[私密报告](SECURITY.md)。
2. 从最新 `main` 创建主题分支。外部贡献者可先 fork，在自己的仓库中推送分支。准备 [go.mod](go.mod) 指定的 Go 版本（1.26.2 或更高）和 Git。
3. 阅读[编码规范](docs/development/CONVENTIONS.md)及[文档索引](docs/README.md)。一个 PR 聚焦一个问题，同时更新受影响的测试和文档。使用自动化助手时请遵循 [AGENTS.md](AGENTS.md)。

## 本地检查

在仓库根目录执行。为避免工作区依赖掩盖模块问题，使用独立终端，Bash 先运行 `export GOWORK=off`，PowerShell 先运行 `$env:GOWORK = 'off'`。`gofmt -l` 只列出需要格式化的文件，请仅整理本次修改的 Go 文件。

```sh
gofmt -l .
go vet -p=2 -tags=standalone ./...
go run -p=2 ./internal/testrun
git diff --check
```

本地入口默认只启动 `./internal/standalone` 的独立检查，该检查内部会执行一次全量测试和静态检查。专项测试可使用 `go run -p=2 ./internal/testrun -- go test -count=1 ./bot`。保留策略和清理预览见[测试产物管理](docs/development/test-artifacts.md)。

| 改动范围 | 补充验证 |
| --- | --- |
| 文档和模板 | 检查相对链接、锚点、代码块、YAML 和模板标签。运行受影响的示例并说明平台 |
| 动作、连接或并发 | 在支持竞态检测的环境运行 `go test -race -count=1 ./...`。复现断线和并发关闭路径 |
| SDK、IPC、Worker 与依赖 | 核对[独立构建](README.md#独立构建检查)、[接口契约](docs/ipc/README.md)和[升级与回退](docs/development/dependency-upgrades.md)。测试新旧消费端 |
| 分发或可信发布 | 按[发行指南](docs/releases/distribution.md)构建本地产物。准备 Node.js 24、npm 11 和 yq v4，执行 `npm --prefix npm run test:publish` 和 `node --test internal/release/inventory.test.mjs` |
| 行为或性能 | 在受控的 Paper 或 Folia 上核对服务端状态。报告游戏版本、人数、登录速率、持续时间及单 bot 开销。mc-testkit 场景以服务端 harness 结果文件为准 |

文档站直接使用仓库中的 Markdown。请把新指南放在对应的功能目录，按[站点维护说明](website/README.md)核对自动生成的侧边栏和原有书签。

## 提交和评审

- 注释和提交说明用中文，标题采用 `<type>(<scope>): <中文描述>`，例如 `fix(ipc): 避免重复发送动作终态`。正文说明原因和影响，不附工具署名。
- 公开行为变更写入 [CHANGELOG 的 Unreleased 段](CHANGELOG.md)。请勿预定下一版本或移动已有标签。
- 提交前用 `git diff --cached --check` 和 `git diff --cached` 核对范围。日志、截图、抓包和原始测试结果保存在 `.tmp/` 或仓库外，禁止提交凭据、真实环境和个人信息。
- 按 [PR 模板](.github/PULL_REQUEST_TEMPLATE.md)填写关联问题、影响范围、实际验证和未覆盖项。检查 [PR CI](.github/workflows/ci.yml) 的结果。维护者评审后采用 squash 合并。

版本由维护者[手动发布](docs/releases/distribution.md#手动发布与恢复)。合并 PR 不会触发发版。
