// mcbot 压测机器人 CLI：批量连接、拟真移动、在线保持。
package main

import (
	"math"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/version"
)

func main() {
	cpuprofile := flag.String("cpuprofile", "", "CPU profile 输出文件")
	addr := flag.String("addr", "127.0.0.1:25565", "服务器地址")
	count := flag.Int("count", 1, "机器人数量")
	protocol := flag.Int("protocol", 763, "协议号")
	prefix := flag.String("prefix", "bot", "用户名前缀")
	ramp := flag.Int("ramp", 6, "每秒登录速率")
	move := flag.Bool("move", true, "是否拟真移动")
	modsim := flag.String("modsim", "", "mod 加载器模拟: forge/fabric/neoforge")
	mods := flag.String("mods", "", "模拟安装的 mod 列表(逗号分隔,如 mymod,fakemod)")
	modchannels := flag.String("modchannels", "", "额外宣告的自定义通道(逗号分隔)")
	chatter := flag.Int("chat", 0, "聊天间隔秒数(0=不聊天)")
	metricsPath := flag.String("metrics", "", "指标 jsonl 输出文件(空=不记录)")
	ipcMode := flag.Bool("ipc", false, "stdin/stdout JSON IPC 模式(外部编排器驱动)")
	shardIndex := flag.Int("shard-index", 0, "分片序号(分布式编排：总群按 shard-count 切分，本进程只起自己那片)")
	shardCount := flag.Int("shard-count", 1, "分片总数")
	indexOffset := flag.Int("index-offset", 0, "用户名序号偏移——多波次编排：各波进程共用序号空间，偏移保证用户名不撞车")
	bench := flag.Bool("bench", false, "资源基准模式：测量并输出 per-bot 内存/CPU 占用后退出")
	jitter := flag.Bool("jitter", true, "登录错峰加随机抖动(防雷群同步)")
	combat := flag.Bool("combat", false, "战斗行为：持续攻击最近实体")
	autoRespawn := flag.Bool("auto-respawn", false, "生命值归零自动重生")
	digAt := flag.String("dig", "", "挖掘目标方块 x,y,z(进服后挖一次至破坏)")
	mixSpec := flag.String("mix", "", "行为编排配比(如 wander:40,combat:30,digger:20,chatter:10)——按 bot 序号取模百分位确定性分配，空串回退传统统一 flag 形态")
	spread := flag.Bool("spread", false, "径向散布：各 bot 持固定罗盘朝向偏置游走，随时间扩散入不同 region")
	moveHz := flag.Int("move-hz", 20, "移动包频率 Hz（20=vanilla 全速；降频直接削减服务端入队压力，压测墙形验证用）")
	// JianManager bot-worker 兼容模式：父进程 spawn 时携带
	// --worker-epoch-generation 即进入契约化 stdin/stdout JSON 行协议。
	// 必须先于 flag.Parse 检测——该参数不在 CLI flag 集内会被拒绝。
	grpcSocket := ""
	gen := 0
	hasGen := false
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "--worker-epoch-generation=") {
			fmt.Sscanf(strings.TrimPrefix(arg, "--worker-epoch-generation="), "%d", &gen)
			hasGen = true
		}
		if strings.HasPrefix(arg, "--grpc-socket=") {
			grpcSocket = strings.TrimPrefix(arg, "--grpc-socket=")
		}
	}
	// gRPC 轨优先：携带 --grpc-socket 即为一等契约模式（ADR-077）
	if grpcSocket != "" {
		runJMGRPC(gen, grpcSocket)
		return
	}
	if hasGen {
		runJMIPC(gen)
		return
	}
	flag.Parse()

	// 指标记录器（可选）
	var metrics *bot.MetricsRecorder
	if *metricsPath != "" {
		m, err := bot.NewMetricsRecorder(*metricsPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "指标文件打开失败: %v\n", err)
		} else {
			metrics = m
			defer metrics.Close()
		}
	}
	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err == nil {
			pprof.StartCPUProfile(f)
			go func() {
				time.Sleep(55 * time.Second)
				pprof.StopCPUProfile()
				f.Close()
				fmt.Println("profile 已写盘")
			}()
		}
	}

	if *ipcMode {
		runIPC()
		return
	}

	shared := version.NewRegistry()
	var connected, disconnected atomic.Int64
	var wg sync.WaitGroup
	fmt.Printf("目标 %s 协议 %d 数量 %d\n", *addr, *protocol, *count)

	// 编排配比解析：name:pct 逗号串→百分位桶。bot 序号 mod 100 落桶
	// 决定行为集——确定性分配保证跨分片/跨轮次复测同构。
	type mixBucket struct {
		role string
		hi   int // 百分位上界（不含）
	}
	var buckets []mixBucket
	if *mixSpec != "" {
		acc := 0
		for _, part := range strings.Split(*mixSpec, ",") {
			kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
			if len(kv) != 2 {
				fmt.Fprintf(os.Stderr, "mix 项非法: %s\n", part)
				os.Exit(2)
			}
			var pct int
			fmt.Sscanf(kv[1], "%d", &pct)
			acc += pct
			buckets = append(buckets, mixBucket{role: kv[0], hi: acc})
		}
		if acc > 100 {
			fmt.Fprintf(os.Stderr, "mix 配比超 100%%\n")
			os.Exit(2)
		}
		if acc < 100 {
			buckets = append(buckets, mixBucket{role: "wander", hi: 100})
		}
	}
	roleOf := func(idx int) string {
		if len(buckets) == 0 {
			return ""
		}
		// 比例缩放牌位：idx*100/count——小集群亦按比例铺满全部桶
		// （纯 idx%100 在 count<100 时只采样首桶，配比失真）。
		p := 0
		if *count > 0 {
			p = idx * 100 / *count
		}
		for _, bk := range buckets {
			if p < bk.hi {
				return bk.role
			}
		}
		return "wander"
	}

	spawned := 0
	for i := 0; i < *count; i++ {
		// 分布式分片：本进程只起属于自己片的 bot——
		// 跨机编排器按同一切分规则在 N 机各起一片，合起来是完整群
		if i%(*shardCount) != *shardIndex {
			continue
		}
		spawned++
		wg.Add(1)
		go func(idx int) {
			// 崩溃隔离：单 bot panic 不得拖垮整群——压测中一个 bot 的
			// 协议边角 crash 是常态事件，隔离后其余 bot 数据仍有效。
			defer func() {
				if r := recover(); r != nil {
					disconnected.Add(1)
					fmt.Fprintf(os.Stderr, "[%d] bot panic 已隔离: %v\n", idx, r)
					if metrics != nil {
						metrics.Record(fmt.Sprintf("%s%d", *prefix, idx), "panic", fmt.Sprintf("%v", r))
					}
				}
			}()
			defer wg.Done()
			// 登录风暴规避：按 ramp 限速错峰 + 窗口内随机抖动
			stagger := time.Duration(idx/(*ramp)) * time.Second
			if *jitter {
				stagger += time.Duration(rand.Intn(900)) * time.Millisecond
			}
			time.Sleep(stagger)
			b := &bot.Bot{
				Username:  fmt.Sprintf("%s%d", *prefix, idx+*indexOffset),
				Protocol:  int32(*protocol),
				SharedReg: shared,
				// 高度表常开：重力落地物理是原版真实性的地基，
				// 内存代价约 28KB/bot 可接受。
				World: bot.NewWorldStore(),
			}
			if *modsim != "" {
				profile := modproto.SimProfile{Loader: modproto.LoaderKind(*modsim)}
				for _, m := range strings.Split(*mods, ",") {
					if m != "" {
						profile.Mods = append(profile.Mods, modproto.ModDefinition{ID: m, Version: "1.0.0"})
					}
				}
				for _, ch := range strings.Split(*modchannels, ",") {
					if ch != "" {
						profile.Channels = append(profile.Channels, ch)
					}
				}
				b.ModProfile(profile)
			}
			// 编排角色前置决策：实体追踪等装配依赖角色——
			// 必须在 bot 构造段决议而非连入后。
			role := roleOf(idx)
			// 实体追踪：combat/dig 等交互行为的目标源。内存有界
			// （per-bot 视距内实体数百级）按需开启。
			if *combat || role == "combat" {
				b.Entities = bot.NewEntityTrackerForVersion(int32(*protocol))
			}
			b.OnDisconnect = func(reason string) {
				disconnected.Add(1)
				if metrics != nil {
					metrics.Record(b.Username, "disconnect", reason)
				}
			}
			if err := b.Connect(*addr); err != nil {
				disconnected.Add(1)
				fmt.Fprintf(os.Stderr, "[%d] 连接失败: %v\n", idx, err)
				if metrics != nil {
					metrics.Record(b.Username, "login_fail", err.Error())
				}
				return
			}
			connected.Add(1)
			if metrics != nil {
				metrics.Record(b.Username, "login_ok", "")
			}
			// 角色语义：wander 游走 / combat 游走+战斗+重生 /
			// digger 游走+就地挖掘循环+重生 / chatter 游走+聊天。
			doMove := *move
			doCombat := *combat
			doRespawn := *autoRespawn
			doDigLoop := false
			doChat := *chatter > 0
			if role != "" {
				doMove = true
				doCombat = role == "combat"
				doRespawn = role == "combat" || role == "digger"
				doDigLoop = role == "digger"
				doChat = role == "chatter"
				if metrics != nil {
					metrics.Record(b.Username, "role", role)
				}
			}
			if doMove {
				go wander(b, idx, *spread, *moveHz)
			}
			if doCombat {
				stop := make(chan struct{})
				go func() {
					select {
					case <-b.Spawned():
						b.CombatLoop(stop)
					case <-b.Done():
					}
				}()
			}
			if doRespawn {
				go respawnLoop(b)
			}
			if doDigLoop {
				go digLoop(b, idx)
			}
			if *digAt != "" {
				go digOnce(b, *digAt)
			}
			if doChat {
				iv := *chatter
				if iv <= 0 {
					iv = 30
				}
				go chatLoop(b, idx, iv)
			}
			b.Run()
		}(i)
	}
	// 状态输出
	go func() {
		for range time.Tick(10 * time.Second) {
			fmt.Printf("在线 %d 断开 %d\n", connected.Load()-disconnected.Load(), disconnected.Load())
		}
	}()
	if *bench {
		go func() {
			// 资源基准：等群稳定后采样 RSS，per-bot 均值输出。
			// 读 /proc/self 是 Linux 直读无依赖路径——压测工具链宿主一致。
			time.Sleep(20 * time.Second)
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			online := connected.Load() - disconnected.Load()
			if online > 0 {
				fmt.Printf("BENCH online=%d heapMB=%.1f perBotKB=%.1f goroutines=%d\n",
					online, float64(ms.HeapAlloc)/1048576, float64(ms.HeapAlloc)/1024/float64(online), runtime.NumGoroutine())
			}
		}()
	}
	wg.Wait()
}

// wander 拟真游走：三态状态机（步行/驻留/冲刺），20hz 发包。
// spread 开启时携带确定性罗盘朝向（黄金角错位），目标点选取沿朝向
// 偏置——群体随时间径向扩散，把负载摊进不同 region/区块域。
func wander(b *bot.Bot, seed int, spread bool, moveHz int) {
	rng := rand.New(rand.NewSource(int64(seed)*7919 + 13))
	// 黄金角（约 137.5°）错位：相邻序号 bot 朝向均匀铺满圆周无共振
	headingRad := float64(seed) * 2.399963
	// vanilla 时序：等服务端首个传送包确立权威位置后才动——
	// 提前发移动包对异步移交服务端（Folia 登录重写）是 play 前垃圾流。
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	tickMs := 50
	if moveHz > 0 && moveHz < 20 {
		tickMs = 1000 / moveHz
	}
	tick := time.NewTicker(time.Duration(tickMs) * time.Millisecond)
	defer tick.Stop()
	x, y, z := b.Position()
	var tx, tz float64
	sprinting := false
	state := 0 // 0 步行 1 驻留 2 冲刺
	stateTTL := 0
	for range tick.C {
		select {
		case <-b.Done():
			return
		default:
		}
		if stateTTL <= 0 {
			// 状态转移：55% 步行 25% 驻留 20% 冲刺
			r := rng.Float64()
			if r < 0.55 {
				state = 0
				stateTTL = 40 + rng.Intn(60)
			} else if r < 0.80 {
				state = 1
				stateTTL = 20 + rng.Intn(40)
			} else {
				state = 2
				stateTTL = 20 + rng.Intn(30)
			}
			if spread {
				// 朝向±40° 扇形内取 12-28m 目标——长程定向漂移叠加局部抖动
				ang := headingRad + (rng.Float64()-0.5)*1.4
				distT := 12 + rng.Float64()*16
				tx = x + math.Sin(ang)*distT
				tz = z + math.Cos(ang)*distT
			} else {
				tx = x + (rng.Float64()-0.5)*48
				tz = z + (rng.Float64()-0.5)*48
			}
		}
		stateTTL--
		yaw := float32(0)
		// 传送重同步：服务端 tp/橡皮筋修正后 b 内坐标已被权威覆盖，
		// 本地积分坐标若继续用旧值会以大跨度回跳触发 moved too quickly。
		sx, _, sz := b.Position()
		if ddx, ddz := sx-x, sz-z; ddx*ddx+ddz*ddz > 25 {
			x, z = sx, sz
			tx, tz = x, z
		}
		// 移动写入仲裁：追击窗口激活期间战斗循环持有写入权，
		// 游走只重同步本地积分坐标不发包——两源并发互拽是原地
		// 抖动与橡皮筋误判的第一成因。
		if b.PursuitActive() {
			x, z = sx, sz
			tx, tz = x, z
			continue
		}
		if state != 1 {
			// vanilla 速度：步行 4.3m/s≈0.215/tick，冲刺 5.6m/s≈0.28/tick
			speed := 0.215 * float64(tickMs) / 50.0
			if state == 2 {
				speed = 0.28 * float64(tickMs) / 50.0
				if !sprinting {
					_ = b.SetSprinting(true)
					sprinting = true
				}
			} else if sprinting {
				_ = b.SetSprinting(false)
				sprinting = false
			}
			dx, dz := tx-x, tz-z
			dist := dx*dx + dz*dz
			if dist > 0.01 {
				inv := speed / sqrt64(dist)
				stepX, stepZ := x+dx*inv, z+dz*inv
				// heightmap 推导水平碰撞：墙体阻挡则轴向滑动，
				// 全阻即滞留（下个状态转移自然脱困）。
				rx, rz := b.CollideHorizontal(stepX, stepZ)
				// 受阻跳跃：全阻时按 vanilla 玩家本能跳越——
				// 无跳跃的游走撞墙即罚站，视觉上等同挂机。
				if rx == x && rz == z {
					b.Jump()
				} else if state == 2 && rng.Float64() < 0.04 {
					// 冲刺偶发跳步——vanilla 玩家冲刺跳的观感常态。
					b.Jump()
				}
				x, z = rx, rz
				// 朝向面向移动方向（vanilla yaw 0 度朝 +Z/南，取反 atan2 角度）
				yaw = float32(math.Atan2(dx, dz) * -180.0 / math.Pi)
			}
		}
		// y 由重力物理权威驱动（b 内状态）——每拍重读，悬空下落/落地贴步
		// 直接体现在发包流上，与 vanilla 客户端形态一致。
		_, cy, _ := b.Position()
		y = cy
		if err := b.SendPositionLook(x, y, z, yaw, 0); err != nil {
			return
		}
	}
}

func sqrt64(v float64) float64 {
	// 牛顿迭代两步够用于移动归一化精度
	if v <= 0 {
		return 0
	}
	guess := v
	for i := 0; i < 8; i++ {
		guess = (guess + v/guess) / 2
	}
	return guess
}

// chatLoop 周期性聊天发包（压测聊天链路）。
func chatLoop(b *bot.Bot, seed, intervalSec int) {
	tick := time.NewTicker(time.Duration(intervalSec) * time.Second)
	defer tick.Stop()
	n := 0
	for range tick.C {
		select {
		case <-b.Done():
			return
		default:
		}
		n++
		if err := b.Chat(fmt.Sprintf("stress-%d-%d", seed, n)); err != nil {
			return
		}
	}
}

// respawnLoop 生命归零自动重生——vanilla 死亡界面点击的自动化形态。
func respawnLoop(b *bot.Bot) {
	tk := time.NewTicker(500 * time.Millisecond)
	defer tk.Stop()
	dead := false
	for {
		select {
		case <-b.Done():
			return
		case <-tk.C:
			hp := b.Health()
			if hp <= 0 && !dead {
				dead = true
				// 死亡界面停顿拟真后再请求重生
				time.AfterFunc(1200*time.Millisecond, func() { _ = b.Respawn() })
			} else if hp > 0 {
				dead = false
			}
		}
	}
}

// digOnce 进服后挖掘指定方块至破坏（x,y,z 逗号分隔）。接近门控：
// 目标在 4.5 格交互距离内才开挖，未接近则每秒重检——编排可先 join 再
// 传送到位，挖掘在就位后自然触发；远离期间的空挖包不再骚扰服务端。
func digOnce(b *bot.Bot, spec string) {
	var x, y, z int32
	if _, err := fmt.Sscanf(spec, "%d,%d,%d", &x, &y, &z); err != nil {
		return
	}
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	// 传送沉淀：vanilla 实证传送确认窗口内挖掘被拒绝，对齐 4 秒。
	select {
	case <-time.After(4 * time.Second):
	case <-b.Done():
		return
	}
	for {
		select {
		case <-b.Done():
			return
		default:
		}
		bx, by, bz := b.Position()
		dx, dy, dz := bx-float64(x)-0.5, by-float64(y)-0.5, bz-float64(z)-0.5
		if dx*dx+dy*dy+dz*dz <= 20.25 {
			break
		}
		select {
		case <-time.After(time.Second):
		case <-b.Done():
			return
		}
	}
	_ = b.DigUntilBreak(x, y, z, 1, 900)
}

// digLoop 编排挖掘循环：就地挖掘身侧方块——游走 digger 角色
// 走到哪挖到哪，服务端可见真实方块破坏流。四水平朝向轮转，
// 空气/基岩等不可挖目标快速失败自然跳过，错误即 noise 不致命。
func digLoop(b *bot.Bot, seed int) {
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	// 传送沉淀纪律与 digOnce 同源
	select {
	case <-time.After(4 * time.Second):
	case <-b.Done():
		return
	}
	rng := rand.New(rand.NewSource(int64(seed)*104729 + 7))
	tick := time.NewTicker(2600 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		select {
		case <-b.Done():
			return
		default:
		}
		bx, by, bz := b.Position()
		// 身侧水平邻位脚下方块：四向轮转避免自我掘落
		dir := rng.Intn(4)
		tx := int32(bx)
		tz := int32(bz)
		switch dir {
		case 0:
			tx++
		case 1:
			tx--
		case 2:
			tz++
		default:
			tz--
		}
		ty := int32(by) - 1
		// 最尽力挖掘：目标不可挖时 DigUntilBreak 自行超时收场
		_ = b.DigUntilBreak(tx, ty, tz, 1, 2000)
	}
}

// hopLoop 原地/游走伴随随机跳跃——vanilla 跳跃冲量由物理层重力积分成弧线。
func hopLoop(b *bot.Bot, seed int) {
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	rng := rand.New(rand.NewSource(int64(seed)*3109 + 41))
	for {
		select {
		case <-b.Done():
			return
		case <-time.After(time.Duration(700+rng.Intn(1800)) * time.Millisecond):
		}
		b.Jump()
	}
}

// buildLoop 身侧脚下随机放置方块——use/place 包压力源；无方块或位置被占由
// 服务端拒绝收场（压测目标是放置包处理路径，不追求成形）。
func buildLoop(b *bot.Bot, seed int) {
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	// 与 digLoop 同源的传送沉淀窗口
	select {
	case <-time.After(4 * time.Second):
	case <-b.Done():
		return
	}
	rng := rand.New(rand.NewSource(int64(seed)*7919 + 97))
	tick := time.NewTicker(2400 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		select {
		case <-b.Done():
			return
		default:
		}
		bx, by, bz := b.Position()
		dir := rng.Intn(4)
		tx := int32(bx)
		tz := int32(bz)
		switch dir {
		case 0:
			tx++
		case 1:
			tx--
		case 2:
			tz++
		default:
			tz--
		}
		// 朝身侧脚下方块顶面放置（direction=1 向上）
		_ = b.PlaceBlock(tx, int32(by)-1, tz, 1)
	}
}
