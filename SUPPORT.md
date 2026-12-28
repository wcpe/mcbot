# mcbot 使用支持

## 常见问题

| 现象 | 先检查 |
| --- | --- |
| 安装后仍是旧版本 | 用 `Get-Command mcbot -All` 或 `type -a mcbot` 检查 PATH。直接调用目标文件执行 `version --json`。参见[切换版本](docs/installation/README.md#切换版本与排查-path) |
| npm 找不到本机程序 | 只安装入口 `@wcpe/mcbot`。检查 Node.js 架构、锁文件、可选依赖和[注册表](docs/releases/distribution.md#npm-cli)。GitHub Packages 还要检查读权限 |
| 版本不匹配、登录失败 | 对照[命令行参考](docs/cli/README.md)，检查游戏版本、`-protocol` 和登录模式。加载器画像与游戏版本分开选择 |
| 收到 `ready` 但没有玩家 | `ready` 仅表示进程已启动。按 [IPC 契约](docs/ipc/README.md)发送 `spawn`，区分 `connected`、`connect_failed` 和 `disconnected` |
| 已收到 `completed` 但世界未变化 | 核对[动作参数](docs/ipc/action-contract.md)、服务端权限、对应事件和 harness 结果。请勿自动重放有副作用的动作 |
| 升级后旧控制端异常 | 核对[兼容矩阵](docs/development/dependency-upgrades.md)及控制协议。v0.24.0 不输出 `exiting`，退出时检查进程状态码 |

## 提交问题

在[问题模板](https://github.com/wcpe/mcbot/issues/new/choose)中选择使用问题、缺陷、需求或文档问题。请摘录版本、平台、安装渠道和最小命令。涉及真实连接时，注明服务端类型、游戏版本、bot 数量和登录速率。把客户端输出和服务端观察分开描述。

公开前替换账号、UUID、真实地址和路径，移除凭据。涉及漏洞或泄露请按[安全政策](SECURITY.md)私下报告。欢迎按[贡献指南](CONTRIBUTING.md)提交修复。
