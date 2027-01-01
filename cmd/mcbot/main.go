// mcbot 压测机器人 CLI：批量连接、拟真移动、在线保持。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/metrics"
	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func main() {
	// Unix 默认会在 stdout 管道破裂时直接退出，无法执行 Bot 清理和返回约定的错误码。
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(runCLI(os.Args[1:]))
}

func (p *processControl) run(args []string) int {
	// 离线查询必须先于 Worker 探测、凭据读取和网络初始化。
	if len(args) > 0 && isVersionArg(args[0]) {
		return runVersion(args[1:], os.Stdout, os.Stderr)
	}
	if len(args) > 0 && args[0] == "capabilities" {
		return runCapabilities(args[1:], os.Stdout, os.Stderr)
	}
	if len(args) > 0 {
		switch args[0] {
		case "init", "validate", "run", "doctor":
			return p.runConfigCLI(args[0], args[1:], os.Stdout, os.Stderr)
		}
	}
	flags := flag.NewFlagSet("mcbot", flag.ContinueOnError)
	// flag 的默认报错会复制未通过校验的原始参数。
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法：mcbot [参数]、mcbot version [--json]、mcbot --version [--json] 或 mcbot capabilities [--json] [--protocol 763] [--require move,use_item]")
		fmt.Fprintln(flags.Output(), "场景：mcbot init|validate|run|doctor [文件] [--json]，使用子命令 --help 查看说明")
		flags.PrintDefaults()
	}
	cpuprofile := flags.String("cpuprofile", "", "CPU profile 输出文件")
	addr := flags.String("addr", "127.0.0.1:25565", "服务器地址")
	count := flags.Int("count", 1, "机器人数量")
	protocolArg := flags.String("protocol", "763", "协议号或游戏版本（例如 767 或 1.21.1）")
	auth := flags.String("auth", "offline", "认证方式: offline/online；online 凭据从 MCBOT_ONLINE_* 环境变量读取")
	prefix := flags.String("prefix", "bot", "用户名前缀")
	ramp := flags.Int("ramp", 6, "每秒登录速率")
	move := flags.Bool("move", true, "是否拟真移动")
	modsim := flags.String("modsim", "", "mod 加载器模拟: forge/fabric/neoforge")
	mods := flags.String("mods", "", "模拟安装的 mod 列表(逗号分隔,如 mymod,fakemod)")
	modchannels := flags.String("modchannels", "", "额外宣告的自定义通道(逗号分隔)")
	chatter := flags.Int("chat", 0, "聊天间隔秒数(0=不聊天)")
	metricsPath := flags.String("metrics", "", "指标 jsonl 输出文件(空=不记录)")
	ipcMode := flags.Bool("ipc", false, "stdin/stdout JSON IPC 模式(外部编排器驱动)")
	shardIndex := flags.Int("shard-index", 0, "分片序号(分布式编排：总群按 shard-count 切分，本进程只起自己那片)")
	shardCount := flags.Int("shard-count", 1, "分片总数")
	indexOffset := flags.Int("index-offset", 0, "用户名序号偏移——多波次编排：各波进程共用序号空间，偏移保证用户名不撞车")
	bench := flags.Bool("bench", false, "资源基准模式：测量并输出 per-bot 内存/CPU 占用后退出")
	jitter := flags.Bool("jitter", true, "登录错峰加随机抖动(防雷群同步)")
	combat := flags.Bool("combat", false, "战斗行为：追击最近可攻击的活体")
	autoRespawn := flags.Bool("auto-respawn", false, "生命值归零自动重生")
	digAt := flags.String("dig", "", "挖掘目标方块 x,y,z(进服后挖一次至破坏)")
	mixSpec := flags.String("mix", "", "行为编排配比(如 wander:40,combat:30,digger:20,chatter:10)——按 bot 序号取模百分位确定性分配，空串回退传统统一 flag 形态")
	spread := flags.Bool("spread", false, "径向散布：各 bot 持固定罗盘朝向偏置游走，随时间扩散入不同 region")
	moveHz := flags.Int("move-hz", 20, "移动包频率 Hz（1..20，默认 20，保留落地和校正包）")
	// JianManager bot-worker 兼容模式：父进程 spawn 时携带
	// --worker-epoch-generation 即进入契约化 stdin/stdout JSON 行协议。
	// 必须先于 flag.Parse 检测——该参数不在 CLI flag 集内会被拒绝。
	grpcSocket := ""
	gen := 0
	hasGen := false
	for _, arg := range args {
		if strings.HasPrefix(arg, "--worker-epoch-generation=") {
			var err error
			gen, err = strconv.Atoi(strings.TrimPrefix(arg, "--worker-epoch-generation="))
			if err != nil || gen < 0 {
				fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT Worker 代次无效")
				return 2
			}
			hasGen = true
		}
		if strings.HasPrefix(arg, "--grpc-socket=") {
			grpcSocket = strings.TrimPrefix(arg, "--grpc-socket=")
			if grpcSocket == "" {
				fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 缺少 gRPC 套接字")
				return 2
			}
		}
	}
	// 普通模式先解析选项，避免把 -prefix version 等选项值当成子命令。
	// Worker 使用独立参数契约，必须在启动前直接检查原始参数。
	if grpcSocket == "" && !hasGen {
		if err := flags.Parse(args); err != nil {
			if err == flag.ErrHelp {
				flags.SetOutput(os.Stderr)
				flags.Usage()
				return 0
			}
			fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 参数缺失或无效，请使用 -h 查看用法")
			return 2
		}
		args = flags.Args()
	}
	if slices.ContainsFunc(args, isVersionArg) {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 版本查询需作为首个参数单独使用")
		return 2
	}
	if slices.Contains(args, "capabilities") {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 能力查询需作为首个参数单独使用")
		return 2
	}
	// gRPC 轨优先：携带 --grpc-socket 即为一等契约模式（ADR-077）
	if grpcSocket != "" {
		return p.runJMGRPC(gen, grpcSocket)
	}
	if hasGen {
		return p.runJMIPC(gen)
	}
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 不接受位置参数")
		return 2
	}
	protocol, ok := version.Resolve(*protocolArg)
	if !ok {
		fmt.Fprintln(os.Stderr, "game_protocol_unsupported 不支持的协议号或游戏版本")
		return 2
	}
	if (*auth != "offline" && *auth != "online") || *count < 1 || *ramp < 1 || *shardCount < 1 || *shardIndex < 0 || *shardIndex >= *shardCount || *moveHz < 1 || *moveHz > 20 || *chatter < 0 || *chatter > 86400 || *indexOffset < 0 {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 无效的数量、登录速率、分片、认证方式、移动频率或聊天间隔")
		return 2
	}
	profile, err := parseModProfile(*modsim, *mods, *modchannels)
	if err != nil || profile != nil && !bot.SupportsModProfile(protocol, profile.Loader) {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT mod 客户端模拟配置无效")
		return 2
	}
	var onlineAuthenticator session.OnlineModeAuthenticator
	if *auth == "online" {
		onlineAuthenticator, err = newOnlineModeAuthenticatorFromEnv()
		if err != nil {
			fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT online-mode 配置无效")
			return 2
		}
	}
	buckets, err := parseMix(*mixSpec)
	if err != nil {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 行为配比无效")
		return 2
	}
	if !*ipcMode && !validServerAddress(*addr) {
		fmt.Fprintln(os.Stderr, "CLI_INVALID_ARGUMENT 直连地址需为主机和有效端口")
		return 2
	}
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()

	// 指标记录器（可选）
	var metricRec *metrics.Recorder
	if *metricsPath != "" {
		m, err := metrics.NewRecorder(*metricsPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "指标文件打开失败")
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
		return p.runIPC()
	}

	shared := version.NewRegistry()
	var online, disconnected atomic.Int64
	var failed atomic.Bool
	var wg sync.WaitGroup
	if _, err := fmt.Printf("协议 %d（%s）数量 %d\n", protocol, data.GameVersion[protocol], *count); err != nil {
		p.failOutput()
		return 1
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

	for i := 0; i < *count; i++ {
		// 分布式分片：本进程只起属于自己片的 bot——
		// 跨机编排器按同一切分规则在 N 机各起一片，合起来是完整群
		if i%(*shardCount) != *shardIndex {
			continue
		}

		wg.Add(1)
		go func(idx int) {
			// 先完成错误记账和指标写入，再通知主协程可以返回退出码、关闭记录器。
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					failed.Store(true)
					disconnected.Add(1)
					fmt.Fprintf(os.Stderr, "[%d] PANIC 机器人异常已隔离\n", idx)
					if metricRec != nil {
						metricRec.Record(fmt.Sprintf("%s%d", *prefix, idx), "panic", "PANIC")
					}
				}
			}()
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
				Protocol:  protocol,
				SharedReg: shared, MoveHz: *moveHz,
				OnlineMode: onlineAuthenticator,
				// 高度表常开：重力落地物理是原版真实性的地基，
				// 内存代价约 28KB/bot 可接受。
				World: bot.NewWorldStore(),
			}
			if profile != nil {
				b.ModProfile(*profile)
			}
			// 编排角色前置决策：实体追踪等装配依赖角色——
			// 必须在 bot 构造段决议而非连入后。
			role := roleOf(idx)
			// 实体追踪：combat/dig 等交互行为的目标源。内存有界
			// （per-bot 视距内实体数百级）按需开启。
			if *combat || role == "combat" || role == "guard" {
				b.Entities = bot.NewEntityTrackerForVersion(protocol)
			}
			b.OnDisconnect = func(string) {
				disconnected.Add(1)
				if metricRec != nil {
					metricRec.Record(b.Username, "disconnect", "CONNECT_ENDED")
				}
			}
			if err := b.ConnectContext(ctx, *addr); err != nil {
				if ctx.Err() != nil {
					return
				}
				failed.Store(true)
				disconnected.Add(1)
				code, message, _ := connectionFailure(err)
				fmt.Fprintf(os.Stderr, "[%d] %s %s\n", idx, code, message)
				if metricRec != nil {
					metricRec.Record(b.Username, "login_fail", code)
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
			d.start(ctx, b, plan, func(error) { fmt.Fprintf(os.Stderr, "[%d] BEHAVIOR_FAILED 行为失败\n", idx) })
			defer d.halt()
			if *autoRespawn && role == "idle" {
				go respawnLoop(b)
			}
			if *digAt != "" {
				go digOnce(b, *digAt)
			}
			if err := b.Run(); err != nil && ctx.Err() == nil {
				failed.Store(true)
				fmt.Fprintf(os.Stderr, "[%d] CONNECT_ENDED 连接意外中断\n", idx)
			}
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
				if _, err := fmt.Printf("在线 %d 断开 %d\n", online.Load(), disconnected.Load()); err != nil {
					p.failOutput()
					return
				}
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
			if _, err := fmt.Printf("BENCH online=%d heapMB=%.1f perBotKB=%.1f goroutines=%d\n", n, float64(ms.HeapAlloc)/1048576, float64(ms.HeapAlloc)/1024/float64(max(1, n)), runtime.NumGoroutine()); err != nil {
				p.failOutput()
			}
			cancel()
		}()
	}
	wg.Wait()
	// 脚本必须能区分服务端拒绝接入和正常到时退出，不能只看进程是否结束。
	if failed.Load() {
		return 1
	}
	return 0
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
					_ = b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionRespawn})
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
	_ = b.ExecuteAction(context.Background(), bot.ActionRequest{
		Kind: bot.ActionDig, X: float64(x), Y: float64(y), Z: float64(z), Face: 1, DurationMS: 900,
	})
}
