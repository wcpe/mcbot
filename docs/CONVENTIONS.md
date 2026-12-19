# 编码与协作规范

## 提交信息

- 格式 `<type>(<scope>): <中文描述>`，结尾不加句号；scope 为包名（bot/behavior/entity/orchestrate/metrics/ipc/modsim）
- 正文中文，写为什么改与改动要点；禁止 AI 署名；作者 wxys233 <1837019522@qq.com>

## 分包规则

- `bot`：单 bot 生命周期——连接、状态、事件循环；对 mcproto 的唯一集成点
- `behavior`：行为层——移动状态机/攻击/挖掘/容器/物品；只操作 bot 暴露的接口
- `entity`：实体跟踪理解层（视野内实体位置/类型缓存）
- `orchestrate`：多 bot 集群编排——ramp/分批/分布；只依赖 bot
- `metrics`：指标采集与 jsonl 输出；零依赖叶子
- `ipc`：stdin/stdout JSON IPC 契约（JianManager 对接面）
- `modsim`：mod 客户端模拟——modlist 配置、通道宣告、自定义包收发
- 依赖方向单向：entity/behavior ← bot ← orchestrate ← 入口；禁止反向与环

## 崩溃隔离纪律（硬规则）

- 单 bot goroutine 必须 recover 隔离：一个 bot 的 panic 不得拖垮进程内其余 bot
- 连接关闭与并发写入的竞态必须显式处理，禁止裸写共享连接

## 性能纪律

- 单 bot 内存/CPU 预算是核心指标：改动须附 per-bot 资源基准（目标压测千级并发）
- 热路径零分配优先；禁止每移动包新建大对象

## 测试纪律

- 行为层测试必须断言服务端可见的真实状态（实体位置/伤害事件），禁止自回声显
- 压测编排回归必须有真机对比基线数字

## 入库禁令与 PR 工作流

- 同 mcproto：过程材料/密钥/绝对路径禁入库；一律 PR + squash + 中文纯文本正文；审查三轮
