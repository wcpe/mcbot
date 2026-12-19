# mcbot — AI 代理入口

## 项目定位
基于 mcproto 的行为机器人与压测编排工具，终态替换 JianManager 的 Node/mineflayer bot worker。支持原版全客户端操作与 mod 客户端模拟。

## 必读
- `.claude/rules/` 全部规则
- `docs/CONVENTIONS.md` 分包规则与崩溃隔离纪律

## 最高频硬约束
- 单 bot panic 不得拖垮进程（recover 隔离+连接关闭竞态显式处理）
- per-bot 资源预算是核心指标
- 行为断言必须在服务端可见状态上
