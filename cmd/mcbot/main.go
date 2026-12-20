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
	bench := flag.Bool("bench", false, "资源基准模式：测量并输出 per-bot 内存/CPU 占用后退出")
	jitter := flag.Bool("jitter", true, "登录错峰加随机抖动(防雷群同步)")
	combat := flag.Bool("combat", false, "战斗行为：持续攻击最近实体")
	autoRespawn := flag.Bool("auto-respawn", false, "生命值归零自动重生")
	digAt := flag.String("dig", "", "挖掘目标方块 x,y,z(进服后挖一次至破坏)")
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
				Username:  fmt.Sprintf("%s%d", *prefix, idx),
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
			// 实体追踪：combat/dig 等交互行为的目标源。内存有界
			// （per-bot 视距内实体数百级）按需开启。
			if *combat {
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
			if *move {
				go wander(b, idx)
			}
			if *combat {
				stop := make(chan struct{})
				go func() {
					select {
					case <-b.Spawned():
						b.CombatLoop(stop)
					case <-b.Done():
					}
				}()
			}
			if *autoRespawn {
				go respawnLoop(b)
			}
			if *digAt != "" {
				go digOnce(b, *digAt)
			}
			if *chatter > 0 {
				go chatLoop(b, idx, *chatter)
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
func wander(b *bot.Bot, seed int) {
	rng := rand.New(rand.NewSource(int64(seed)*7919 + 13))
	// vanilla 时序：等服务端首个传送包确立权威位置后才动——
	// 提前发移动包对异步移交服务端（Folia 登录重写）是 play 前垃圾流。
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	tick := time.NewTicker(50 * time.Millisecond)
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
			tx = x + (rng.Float64()-0.5)*48
			tz = z + (rng.Float64()-0.5)*48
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
		if state != 1 {
			// vanilla 速度：步行 4.3m/s≈0.215/tick，冲刺 5.6m/s≈0.28/tick
			speed := 0.215
			if state == 2 {
				speed = 0.28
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
