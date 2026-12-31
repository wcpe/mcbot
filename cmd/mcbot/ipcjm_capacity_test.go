package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func (capTestSink) Action(actionEvent)       {}
func (capTestSink) Progress(scriptProgress)  {}
func (capTestSink) Scheduled(scheduleResult) {}

type capTestSink struct{}

func (capTestSink) WorkerReady(*jmRuntime)                  {}
func (capTestSink) Heartbeat(int64, int64, uint64, int64)   {}
func (capTestSink) BotState([]*jmSnapshot)                  {}
func (capTestSink) BotEvent(string, string, map[string]any) {}
func (capTestSink) BotError(string)                         {}

func TestCapacityFreedOnFailure(t *testing.T) {
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	rt.maxBots = 2
	mk := func(id string) jmBotConfig {
		return jmBotConfig{ID: id, Name: id, Host: "127.0.0.1", Port: 1, ConnectNotBeforeUnixMs: time.Now().Add(time.Hour).UnixMilli(), Version: "1.20.1", Generation: 1, SessionID: "s"}
	}
	res := rt.createBots([]jmBotConfig{mk("a"), mk("b")})
	for _, r := range res {
		if !r.Accepted {
			t.Fatalf("首批应全接纳: %+v", r)
		}
	}
	// 容量已满——第三个应拒
	res = rt.createBots([]jmBotConfig{mk("c")})
	if res[0].Accepted {
		t.Fatal("满员应拒绝")
	}
	// 失败一个：容量必须释放（修复前失败 bot 永久占坑）
	old := rt.bots["a"]
	rt.fail(old, "CONNECT_FAILED", "test")
	res = rt.createBots([]jmBotConfig{mk("c")})
	if !res[0].Accepted {
		t.Fatal("失败释放后应能再入")
	}
	// counters 不错乱：connecting 失败一个后不应再扣
	before := rt.connectingBots.Load()
	rt.fail(old, "CONNECT_FAILED", "repeat")
	if rt.connectingBots.Load() != before {
		t.Fatal("重复失败不得重复扣账")
	}
}

func TestCapacityStopAccounting(t *testing.T) {
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	rt.maxBots = 1
	mk := func(id string) jmBotConfig {
		return jmBotConfig{ID: id, Name: id, Host: "127.0.0.1", Port: 1, ConnectNotBeforeUnixMs: time.Now().Add(time.Hour).UnixMilli(), Version: "1.20.1", Generation: 1, SessionID: "s"}
	}
	rt.createBots([]jmBotConfig{mk("x")})
	// connecting 态停止：connecting 计数恰好出账一次
	rt.stopBots([]string{"x"})
	if got := rt.connectingBots.Load(); got != 0 {
		t.Fatalf("停止后 connecting 应归零, got %d", got)
	}
	res := rt.createBots([]jmBotConfig{mk("y")})
	if !res[0].Accepted {
		t.Fatal("停止释放后应能再入")
	}
}

type capacityPulseSink struct {
	capTestSink
	counts chan [2]int64
}

func (s capacityPulseSink) Heartbeat(active, connecting int64, _ uint64, _ int64) {
	s.counts <- [2]int64{active, connecting}
}

func TestJMCapacityChangesReachWorkerWithoutPeriodicWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := make(chan [2]int64, 50)
		rt := newJMRuntime(1, capacityPulseSink{counts: ch})
		defer rt.shutdown()
		rt.capacityChanged = make(chan struct{}, 1)
		stop := make(chan struct{})
		defer close(stop)
		go rt.heartbeatLoop(stop)
		synctest.Wait()
		bots := make([]jmBotInstance, 24)
		change := func(start, end int, status string) {
			rt.mu.Lock()
			for i := start; i < end; i++ {
				rt.account(&bots[i], status)
			}
			rt.mu.Unlock()
			synctest.Wait()
		}
		expect := func(delay time.Duration, a, c int64) {
			time.Sleep(delay)
			synctest.Wait()
			if len(ch) != 1 {
				t.Fatalf("容量变更未合并成单个通知，收到 %d 条", len(ch))
			}
			if got := <-ch; got != [2]int64{a, c} {
				t.Fatalf("收到 %v，期望在线 %d、连接中 %d", got, a, c)
			}
		}
		change(0, 24, "connecting")
		expect(100*time.Millisecond, 0, 24)
		change(0, 23, "active")
		expect(100*time.Millisecond, 23, 1)
		change(23, 24, "active")
		expect(100*time.Millisecond, 24, 0)
		change(0, 1, "")
		expect(100*time.Millisecond, 23, 0)
		change(0, 24, "")
		expect(100*time.Millisecond, 0, 0)
		change(0, 24, "")
		expect(9500*time.Millisecond, 0, 0)
	})
}

func TestJMLegacyCapacityKeepsOnlyPeriodicHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := make(chan [2]int64, 2)
		rt := newJMRuntime(1, capacityPulseSink{counts: ch})
		defer rt.shutdown()
		stop := make(chan struct{})
		defer close(stop)
		go rt.heartbeatLoop(stop)
		synctest.Wait()
		rt.mu.Lock()
		rt.account(&jmBotInstance{}, "active")
		rt.mu.Unlock()
		time.Sleep(9 * time.Second)
		synctest.Wait()
		if len(ch) != 0 {
			t.Fatal("普通 JSON 通道不应提前上报")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(ch) != 1 || <-ch != [2]int64{1, 0} {
			t.Fatal("普通 JSON 心跳应继续上报在线人数")
		}
	})
}
