// mcbot 压测机器人 CLI：批量连接、拟真移动、在线保持。
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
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
	flag.Parse()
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

	shared := version.NewRegistry()
	var connected, disconnected atomic.Int64
	var wg sync.WaitGroup
	fmt.Printf("目标 %s 协议 %d 数量 %d\n", *addr, *protocol, *count)

	for i := 0; i < *count; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			// 登录风暴规避：按 ramp 限速错峰
			time.Sleep(time.Duration(idx/(*ramp)) * time.Second)
			b := &bot.Bot{
				Username:  fmt.Sprintf("%s%d", *prefix, idx),
				Protocol:  int32(*protocol),
				SharedReg: shared,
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
			b.OnDisconnect = func(reason string) {
				disconnected.Add(1)
			}
			if err := b.Connect(*addr); err != nil {
				disconnected.Add(1)
				fmt.Fprintf(os.Stderr, "[%d] 连接失败: %v\n", idx, err)
				return
			}
			connected.Add(1)
			if *move {
				go wander(b, idx)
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
	wg.Wait()
}

// wander 拟真游走：三态状态机（步行/驻留/冲刺），20hz 发包。
func wander(b *bot.Bot, seed int) {
	rng := rand.New(rand.NewSource(int64(seed)*7919 + 13))
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	x, y, z := b.Position()
	var tx, tz float64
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
		if state != 1 {
			speed := 0.2
			if state == 2 {
				speed = 0.43
			}
			dx, dz := tx-x, tz-z
			dist := dx*dx + dz*dz
			if dist > 0.01 {
				inv := speed / sqrt64(dist)
				x += dx * inv
				z += dz * inv
			}
		}
		yaw := float32(0)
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
