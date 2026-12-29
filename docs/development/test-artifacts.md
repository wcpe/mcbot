---
slug: /test-artifacts
sidebar_label: 测试产物管理
sidebar_position: 8
---

# 测试产物管理

在仓库根目录运行。PowerShell 先执行 `$env:GOWORK = 'off'`，Bash 先执行 `export GOWORK=off`。下列命令只作用于当前工作树。

```sh
go run -p=2 ./internal/testrun
go run -p=2 ./internal/testrun -jobs 1 -- go test -count=1 ./...
go run -p=2 ./internal/testrun clean
go run -p=2 ./internal/testrun clean -apply
```

第一行执行仓库全量检查。第二行给出带自定义命令的用法。最后两行分别预览和执行轮换。直接运行 `go test` 仍遵循 Go 原有行为，不会触发报告轮换。

## 控制资源占用

默认入口只执行一次 `go test -count=1 -tags=standalone -timeout=12m -v ./internal/standalone`。其中的独立模块验收包含一次完整的普通测试。用 `-tags=standalone ./...` 遍历全仓会在外层重复执行普通测试。只改局部时可运行 `go run -p=2 ./internal/testrun -- go test -count=1 ./bot`。CLI 和 IPC 客户端测试分别在包内共享一份本次构建的可执行文件，测试进程结束后回收。

外层 `-p=2` 控制构建入口本身时的并发。入口默认把子进程的 `GOMAXPROCS` 设为 2，若当前值更低则沿用。可用 `-jobs 1` 进一步降低负载。这会影响 Go 工具默认的并行构建包数和单进程执行 Go 代码的并行度。显式指定的 `go test -p`、`-parallel` 和命令自己的并发设置仍会生效。

该设置不限制整台机器的 CPU 百分比，也不限制 Java、Node.js、磁盘 I/O 和其他终端。建议逐仓运行全量测试，开发时只运行受影响的包。并发行为测试仍会启动独立进程、连接或 goroutine。

## 中间文件和报告

- `MC_TEST_WORK` 是系统临时目录下的本轮独占目录。子进程的 `TEMP`、`TMP` 和 `TMPDIR` 同样指向它。把临时安装、解包文件、世界存档和专门隔离的缓存写到这里。正常完成、返回失败或入口处理到中断后都会尝试回收。不会清理开发机原有的共享缓存。
- `MC_TEST_REPORTS` 是 `.tmp/test-runs/run-编号/reports`。只把有复查价值且已脱敏的小型结果写到这里。入口不会复制控制台输出。它只在结束时写入 `summary.json`，记录仓库标识、运行编号、结束时间和退出码。
- 退出前要停止本轮服务并释放文件句柄。入口只管理它启动的命令，不负责其他终端或后台服务。强制终止进程或断电可能留下未完成目录，需要先核对进程和归属再单独处理。
- 若需要保留某一轮，在该运行目录中创建空文件 `.keep`，与 `summary.json` 同级。取消保留后下次轮换重新纳入计算。请勿把凭据、原始通讯内容或用户配置放入报告目录。

## 默认轮换

每次测试开始前和结束后各检查一次。按结束时间从新到旧保留，先剔除过期项，超过份数或剩余空间的记录整轮清理。一次超大的报告可能不被保留。

| 参数 | 默认值 | 用途 |
| --- | --- | --- |
| `-keep-pass` | 1 | 成功记录数 |
| `-keep-fail` | 2 | 失败记录数 |
| `-max-age` | 168h | 最长保留时间 |
| `-max-mib` | 32 | 两类报告合计的逻辑文件大小上限，单位 MiB |

可在运行或清理时修改上述参数。以下两条命令先预览、再清理所有未标记保留的已完成记录。

```sh
go run -p=2 ./internal/testrun clean -keep-pass 0 -keep-fail 0
go run -p=2 ./internal/testrun clean -keep-pass 0 -keep-fail 0 -apply
```

轮换只识别本仓库下名称及完成标记匹配的运行目录。链接入口、未完成的目录、手动保留的记录、旧版零散文件和外部路径不计入额度。多个测试可以同时运行，只有清理阶段使用 `.rotate` 目录互斥。如果锁长时间残留，先确认没有正在收尾的测试，再检查这个空目录。不要整体删除 `.tmp`。
