# mcbot — AI 代理入口

## 项目定位
基于 mcproto 的行为机器人与压测编排工具，终态替换 JianManager 的 Node/mineflayer bot worker。支持原版全客户端操作与 mod 客户端模拟。

## 必读
- `.claude/rules/` 全部规则
- `docs/CONVENTIONS.md` 分包规则与崩溃隔离纪律
- `CONTRIBUTING.md` 本地检查、接口边界和 PR 要求
- `SECURITY.md` 安全报告、凭据和发行身份边界

## 最高频硬约束
- 单 bot panic 不得拖垮进程（recover 隔离+连接关闭竞态显式处理）
- per-bot 资源预算是核心指标
- 行为断言必须在服务端可见状态上

## 文档真源

- 根目录 `README.md` 只保留定位、安装和最小使用示例
- `docs/` 记录安装、IPC、动作、发行、依赖和可信发布细节
- `CHANGELOG.md` 只记录已发布版本和 Unreleased 条目
- 服务端业务验收以 harness 结果文件为真源，客户端动作事件不能替代服务端判定
