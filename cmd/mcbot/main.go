// mcbot 压测机器人 CLI：批量连接、拟真移动、在线保持。
package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/metrics"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func main() {
	cpuprofile := flag.String("cpuprofile", "", "CPU profile 输出文件")
	addr := flag.String("addr", "127.0.0.1:25565", "服务器地址")
	count := flag.Int("count", 1, "机器人数量")
	protocol := flag.Int("protocol", 763, "协议号")
	auth := flag.String("auth", "offline", "认证方式: offline/online；online 凭据从 MCBOT_ONLINE_* 环境变量读取")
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
	combat := flag.Bool("combat", false, "战斗行为：追击最近可攻击的活体")
	autoRespawn := flag.Bool("auto-respawn", false, "生命值归零自动重生")
	digAt := flag.String("dig", "", "挖掘目标方块 x,y,z(进服后挖一次至破坏)")
	mixSpec := flag.String("mix", "", "行为编排配比(如 wander:40,combat:30,digger:20,chatter:10)——按 bot 序号取模百分位确定性分配，空串回退传统统一 flag 形态")
	spread := flag.Bool("spread", false, "径向散布：各 bot 持固定罗盘朝向偏置游走，随时间扩散入不同 region")
	moveHz := flag.Int("move-hz", 20, "移动包频率 Hz（1..20，默认 20，保留落地和校正包）")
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
	if _, ok := version.Resolve(strconv.Itoa(*protocol)); !ok || (*auth != "offline" && *auth != "online") || *count < 1 || *ramp < 1 || *shardCount < 1 || *shardIndex < 0 || *shardIndex >= *shardCount || *moveHz < 1 || *moveHz > 20 || *chatter < 0 || *chatter > 86400 || *indexOffset < 0 {
		fmt.Fprintln(os.Stderr, "无效的协议、数量、登录速率、分片、移动频率或聊天间隔")
		os.Exit(2)
	}
	var onlineAuthenticator *session.SessionServerAuthenticator
	if *auth == "online" {
		var err error
		onlineAuthenticator, err = newOnlineModeAuthenticatorFromEnv()
		if err != nil {
			fmt.Fprintf(os.Stderr, "online-mode 配置无效: %v\n", err)
			os.Exit(2)
		}
	}
	buckets, err := parseMix(*mixSpec)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 指标记录器（可选）
	var metricRec *metrics.Recorder
	if *metricsPath != "" {
		m, err := metrics.NewRecorder(*metricsPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "指标文件打开失败: %v\n", err)
		} else {
			metricRec = m
			defer metricRec.Close()
		}
	}
	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err == nil {
			defer f.Close()
			if err := pprof.StartCPUProfile(f); err == nil {
				defer pprof.StopCPUProfile()
			}
		}
	}

	if *ipcMode {
		runIPC()
		return
	}

	shared := version.NewRegistry()
	var online, disconnected atomic.Int64
	var wg sync.WaitGroup
	fmt.Printf("目标 %s 协议 %d 数量 %d\n", *addr, *protocol, *count)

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

	for i := 0; i < *count; i++ {
		// 分布式分片：本进程只起属于自己片的 bot——
		// 跨机编排器按同一切分规则在 N 机各起一片，合起来是完整群
		if i%(*shardCount) != *shardIndex {
			continue
		}

		wg.Add(1)
		go func(idx int) {
			// 崩溃隔离：单 bot panic 不得拖垮整群——压测中一个 bot 的
			// 协议边角 crash 是常态事件，隔离后其余 bot 数据仍有效。
			defer func() {
				if r := recover(); r != nil {
					disconnected.Add(1)
					fmt.Fprintf(os.Stderr, "[%d] bot panic 已隔离: %v\n", idx, r)
					if metricRec != nil {
						metricRec.Record(fmt.Sprintf("%s%d", *prefix, idx), "panic", fmt.Sprintf("%v", r))
					}
				}
			}()
			defer wg.Done()
			// 登录风暴规避：按 ramp 限速错峰 + 窗口内随机抖动
			stagger := time.Duration(idx/(*ramp)) * time.Second
			if *jitter {
				stagger += time.Duration(rand.Intn(900)) * time.Millisecond
			}
			select {
			case <-time.After(stagger):
			case <-ctx.Done():
				return
			}
			b := &bot.Bot{
				Username:  fmt.Sprintf("%s%d", *prefix, idx+*indexOffset),
				Protocol:  int32(*protocol),
				SharedReg: shared, MoveHz: *moveHz,
				OnlineMode: onlineAuthenticator,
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
			if *combat || role == "combat" || role == "guard" {
				b.Entities = bot.NewEntityTrackerForVersion(int32(*protocol))
			}
			b.OnDisconnect = func(reason string) {
				disconnected.Add(1)
				if metricRec != nil {
					metricRec.Record(b.Username, "disconnect", reason)
				}
			}
			if err := b.ConnectContext(ctx, *addr); err != nil {
				disconnected.Add(1)
				fmt.Fprintf(os.Stderr, "[%d] 连接失败: %v\n", idx, err)
				if metricRec != nil {
					metricRec.Record(b.Username, "login_fail", err.Error())
				}
				return
			}
			online.Add(1)
			defer online.Add(-1)
			defer b.Close()
			stop := context.AfterFunc(ctx, b.Close)
			defer stop()
			if metricRec != nil {
				metricRec.Record(b.Username, "login_ok", "")
			}
			// 角色语义：wander 游走 / combat 游走+战斗+重生 /
			if role != "" && metricRec != nil {
				metricRec.Record(b.Username, "role", role)
			}
			if role == "" {
				switch {
				case *combat:
					role = "combat"
				case *move:
					role = "wander"
				default:
					role = "idle"
				}
				if *chatter > 0 {
					go chatLoop(b, idx, *chatter)
				}
			}
			plan, _ := parseBehavior(role, "", nil)
			plan.config.Spread = *spread
			plan.stationary = !*move && len(buckets) == 0
			plan.noRespawn = !*autoRespawn && len(buckets) == 0
			if role == "chatter" && *chatter > 0 {
				plan.config.IntervalMs = int64(*chatter) * 1000
			}
			var d driver
			d.start(ctx, b, plan, func(err error) { fmt.Fprintf(os.Stderr, "[%d] 行为失败: %v\n", idx, err) })
			defer d.halt()
			if *autoRespawn && role == "idle" {
				go respawnLoop(b)
			}
			if *digAt != "" {
				go digOnce(b, *digAt)
			}
			_ = b.Run()
		}(i)
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fmt.Printf("在线 %d 断开 %d\n", online.Load(), disconnected.Load())
			}
		}
	}()
	if *bench {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Second):
			}
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			n := online.Load()
			fmt.Printf("BENCH online=%d heapMB=%.1f perBotKB=%.1f goroutines=%d\n", n, float64(ms.HeapAlloc)/1048576, float64(ms.HeapAlloc)/1024/float64(max(1, n)), runtime.NumGoroutine())
			cancel()
		}()
	}
	wg.Wait()
}

type mixBucket struct {
	role string
	hi   int
}

func parseMix(spec string) ([]mixBucket, error) {
	if spec == "" {
		return nil, nil
	}
	var buckets []mixBucket
	acc := 0
	for _, part := range strings.Split(spec, ",") {
		name, weight, ok := strings.Cut(strings.TrimSpace(part), ":")
		role := strings.TrimSpace(name)
		p, err := parseBehavior(role, "", nil)
		n, numErr := strconv.Atoi(strings.TrimSpace(weight))
		if !ok || role == "" || err != nil || numErr != nil || n < 1 || n > 100-acc {
			return nil, fmt.Errorf("行为配比 %q 无效，需已知角色、正整数且总量不超过 100%%", part)
		}
		acc += n
		buckets = append(buckets, mixBucket{p.name, acc})
	}
	if acc < 100 {
		buckets = append(buckets, mixBucket{"wander", 100})
	}
	return buckets, nil
}

func chatLoop(b *bot.Bot, seed, intervalSec int) {
	tick := time.NewTicker(time.Duration(intervalSec) * time.Second)
	defer tick.Stop()
	n := 0
	select {
	case <-b.Spawned():
	case <-b.Done():
		return
	}
	for {
		select {
		case <-b.Done():
			return
		case <-tick.C:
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
			s := b.State()
			if !s.HealthKnown {
				continue
			}
			hp := s.Health
			if hp <= 0 && !dead {
				dead = true
				// 死亡界面停顿拟真后再请求重生
				if pause(context.Background(), b, 1200*time.Millisecond) != nil {
					return
				}
				if state := b.State(); state.HealthKnown && state.Health <= 0 {
					_ = b.Respawn()
				}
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
