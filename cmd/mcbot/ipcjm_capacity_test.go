package main

import (
	"testing"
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
