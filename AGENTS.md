# mcbot 代理协作指南

mcbot 基于 [mcproto](https://github.com/wcpe/mcproto) 管理机器人生命周期、动作、普通 IPC、Worker 和场景调度。它运行无头客户端。GUI 画面和服务端业务判定在外部完成。

## 开始工作

1. 执行 `git status --short --branch` 和 `go env GOWORK`，确认分支、已有改动和本地工作区依赖。保留他人的工作，限定本次修改范围。
2. 阅读 [.claude/rules/](.claude/rules/) 下的全部规则、[包边界](docs/development/CONVENTIONS.md)、[贡献指南](CONTRIBUTING.md)和[安全政策](SECURITY.md)。
3. 改命令前核对 [CLI](docs/cli/README.md)、[IPC](docs/ipc/README.md) 和[动作对照](docs/ipc/action-contract.md)。升级 mcproto 先核对[依赖矩阵](docs/development/dependency-upgrades.md)。

## 实现与测试

- `bot` 管理单个连接与行为，`cmd/mcbot` 管理入口和编排。协议数据和编解码改动应在 mcproto 中实现。
- 检查单 bot 的 panic 隔离、并发写入、断线收尾、重连代次及每个请求的终态数量。性能改动记录单 bot 内存和 CPU 基准。
- 区分动作受理、客户端完成和服务端效果。涉及 mc-testkit 的业务验收以服务端 harness 结果文件为准。

## 交付前

在仓库根目录使用独立终端，Bash 执行 `export GOWORK=off`，PowerShell 执行 `$env:GOWORK = 'off'`。按改动范围执行[贡献指南](CONTRIBUTING.md)中的专项检查。Go 代码的基础检查如下。

```sh
gofmt -l .
go vet -p=2 -tags=standalone ./...
go run -p=2 ./internal/testrun
```

- 同步[使用文档](docs/README.md)和[变更记录](CHANGELOG.md)。只在正式标签确定后填写版本号。
- 按[测试产物规则](.claude/rules/test-artifacts.md)运行和收尾。专项测试用 `go run ./internal/testrun -- 命令 参数`，大文件使用 `MC_TEST_WORK`，只将脱敏摘要交给 `MC_TEST_REPORTS`。检查暂存差异、链接和隐私，列明运行过的命令、结果和未覆盖范围。
- 注释和提交说明使用中文。提交、推送、PR、合并及发布按当前授权范围执行。[发布与恢复](docs/releases/distribution.md#手动发布与恢复)由维护者手动选择模式及渠道。
