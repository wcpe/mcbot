package e2e

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

func rssKB() int64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapInuse) / 1024
}

func TestBotResourceRelease(t *testing.T) {
	srv := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	reg := version.NewRegistry()
	gBase := runtime.NumGoroutine()
	rssBase := rssKB()
	const N = 100
	bots := make([]*bot.Bot, 0, N)
	for i := 0; i < N; i++ {
		b := &bot.Bot{Username: fmt.Sprintf("lk%d", i), Protocol: 763, SharedReg: reg}
		if err := b.Connect(srv.BoundAddr().String()); err != nil {
			t.Fatalf("bot %d connect: %v", i, err)
		}
		go b.Run()
		bots = append(bots, b)
	}
	time.Sleep(2 * time.Second)

	gBefore := runtime.NumGoroutine()
	rssBefore := rssKB()
	t.Logf("运行中: goroutine=%d heapInuse=%dKB", gBefore, rssBefore)

	// 全停：关闭连接，Run 循环应随读错误退出
	for _, b := range bots {
		b.Close()
	}
	// 等待退出链传导演完
	time.Sleep(1500 * time.Millisecond)
	// 强制 GC + 归还 OS
	debug.FreeOSMemory()
	time.Sleep(300 * time.Millisecond)

	gAfter := runtime.NumGoroutine()
	rssAfter := rssKB()
	t.Logf("停止后: goroutine=%d heapInuse=%dKB", gAfter, rssAfter)

	// goroutine 泄漏断言：停止后应回到基线附近（每 bot 常态 3-4 条协程，
	// 全停后增量容差 10 条吸收测试框架自身调度与懒退出）。
	if gAfter-gBase > 10 {
		t.Errorf("goroutine 泄漏: 基线 %d 运行 %d 停止后 %d（净增 %d）", gBase, gBefore, gAfter, gAfter-gBase)
	}
	// 堆留存断言：停止后堆应显著回落——100 bot 实体/世界数据若仍被引用则不见回落
	growthRun := rssBefore - rssBase
	growthAfter := rssAfter - rssBase
	if growthRun > 2048 && float64(growthAfter) > float64(growthRun)*0.8 {
		t.Errorf("堆未回落: 净增运行 %dKB 停止后 %dKB（回落不足 20%%）", growthRun, growthAfter)
	}
	t.Logf("净增: 运行 %dKB 停止后 %dKB", growthRun, growthAfter)
}
