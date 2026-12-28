# 安全政策

## 私下报告

登录 GitHub 后使用 [私密漏洞报告](https://github.com/wcpe/mcbot/security/advisories/new)。请勿在公开 issue、PR、提交或 CI 日志中披露未修复问题。若表单无法访问，请先在[仓库安全页](https://github.com/wcpe/mcbot/security)查找 **Report a vulnerability**。仍无法使用时，可在公开讨论中只请求私下联系方式，不要附问题细节。参见 [GitHub 私密报告说明](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/report-privately)。

请提供以下信息，便于维护者判断影响范围。

- mcbot 的版本或提交、安装渠道、操作系统和架构。
- 受影响的入口，例如 CLI、SDK、普通 IPC、Worker 或发行文件。涉及下载时附文件名与摘要。
- 在隔离环境中观察到的现象、最小复现条件、预期结果和影响。使用合成数据，仅提供必要的脱敏片段。

即使私下报告，也不要上传令牌、密钥、真实账号或 UUID、服务器地址、完整抓包或本机路径。若凭据已经公开，先撤销并轮换，再通知维护者处理残留内容。

## 版本与披露

优先在[最新稳定版](https://github.com/wcpe/mcbot/releases/latest)和 `main` 上确认问题。旧版本请注明最后一个已知正常版本，是否回移修复按影响评估。请与维护者协调披露时间。发布后可查阅[安全公告](https://github.com/wcpe/mcbot/security/advisories)和[变更记录](CHANGELOG.md)。

## 安全使用

- 只在获授权的环境运行机器人。在线认证材料通过受控环境变量传入，不写入命令行、配置示例或日志。
- 按[安装指南](docs/installation/README.md)校验平台文件、清单与摘要。按[可信发布说明](docs/releases/trusted-publishing.md)核对渠道、签发身份和来源。
- 仅向受信任的控制端开放 IPC 和 Worker。不要将来自不可信来源的指令直接交给机器人执行。
