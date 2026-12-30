---
slug: /contents
sidebar_label: 全部文档
sidebar_position: 2
---

# mcbot 文档

[在线阅读](https://mcbot.wcpe.top/) · [mcproto 文档](https://mcproto.wcpe.top/)

## 使用者入口

- [根目录 README](../README.md) 了解项目定位、安装方式和最小命令
- [安装指南](installation/README.md) 选择 Release、Go、npm 或 GitHub Packages，并完成校验、升级和回退
- [命令行参考](cli/README.md) 查看版本字段、参数表、画像、认证和分片用法
- [独立场景](cli/scenarios.md) 生成、校验、诊断和运行 YAML 或 JSON 场景
- [失败处理与执行摘要](cli/failure.md) 设置幂等查询重试、失败分支和有界清理，核对客户端退出状态
- [等待响应与提取字段](cli/responses.md) 用服务端返回的数据选择选项，检查后续提交
- [发行指南](releases/distribution.md) 了解五平台程序、npm 包、清单和离线验收
- [普通 JSON IPC](ipc/README.md) 了解版本协商、请求关联、异步动作、[事件订阅与流量控制](ipc/README.md#事件订阅与流量控制)、[关闭次序](ipc/README.md#错误与退出)和[跨语言回归](ipc/README.md#跨语言回归)
- [消息订阅与等待](ipc/messages.md) 按 Bot、代次、出生轮次及游标匹配服务端通知
- [二进制插件消息](ipc/payloads.md) 分别管理频道声明和本地订阅，在同一连接上收发多轮请求
- [IPC v1 契约与会话样例](ipc/v1.md) 离线校验 JSON Schema，在 Kotlin 等控制端回放连接、动作、错误和退出
- [动作执行语义](ipc/action-contract.md) 了解 CLI、IPC、Worker 和场景动作的共用边界
- [容器说明](../container/README.md) 了解 OCI 构建、摘要运行和只读容器验收

## 维护者入口

- [测试产物管理](development/test-artifacts.md) 设置并行度、预览清理并轮换测试报告

- [依赖升级与回退](development/dependency-upgrades.md) 维护 mcproto 兼容矩阵和版本切换流程
- [可信发布](releases/trusted-publishing.md) 配置 npm、GitHub Packages、GHCR 和来源证明
- [包边界与协作规范](development/CONVENTIONS.md) 了解 Go 包、性能和崩溃隔离要求
- [贡献指南](../CONTRIBUTING.md) 了解代码、测试、PR 和隐私规则
- [使用支持](../SUPPORT.md) 定位安装、连接和动作问题
- [安全政策](../SECURITY.md) 报告安全问题
- [变更记录](../CHANGELOG.md) 查看已发布版本和 Unreleased 内容

## 验收边界

协议连接和本地动作属于客户端验证。服务端业务结果、方块变化、伤害、窗口状态和压测 PASS 或 FAIL 需要由真实服务端或 harness 产生结果文件。临时日志、指标、截图和发行产物放在 `.tmp/` 或库外，不放入长期文档。
