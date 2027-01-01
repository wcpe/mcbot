package main

import (
	"io"
	"runtime"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
)

func TestIPCBehaviorReplacement(t *testing.T) {
	c, ln := lifecycleClient(t)
	messageConnect(t, c, ln, "a", 763, 1)
	start := func(req string) {
		messageSend(t, c, ipcCommand{Cmd: "behave", ID: "a", RequestID: req, Role: "wander"})
		if e := messageNext(t, c, "action", "a"); e.Status != "accepted" || e.RequestID != req {
			t.Fatal("行为未受理")
		}
	}
	start("one")
	messageNext(t, c, "behavior_changed", "a")
	start("two")
	var changed, ended bool
	for range 2 {
		select {
		case ev := <-c.Events():
			if ev.Event == "behavior_changed" && ev.RequestID == "two" {
				changed = true
			}
			if ev.Event == "action" && ev.RequestID == "one" && ev.Terminal && ev.Status == "cancelled" && ev.ErrorCode == "ACTION_CANCELLED" {
				ended = true
			}
		case <-time.After(2 * time.Second):
			t.Fatal("切换行为后旧请求仍在等待")
		}
	}
	if !ended || !changed {
		t.Fatal("行为替换终态丢失")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	if e := messageNext(t, c, "action", "a"); !e.Terminal || e.RequestID != "two" || e.ErrorCode != "ACTION_CONNECTION_ENDED" {
		t.Fatal("关闭遗漏新行为")
	}
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	lifecycleQuit(t, c)
}

// 每轮使用独立连接，在同一进程反复启动接收、动作定时器和订阅再并发关闭。
func TestIPCReclaimsConnections(t *testing.T) {
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p := newTestIPCOutput(t, io.Discard)
	s := newIPCSession()
	s.negotiatedVersion = 1
	before := runtime.NumGoroutine()
	for i := uint64(1); i <= 20; i++ {
		x := p.spawn(s, ipcCommand{Cmd: "spawn", ID: "a", Username: "Probe", Addr: server.BoundAddr().String(), Protocol: 763}, false, i)
		if x == nil {
			t.Fatal("连接失败")
		}
		readQueued(t, p.ipc, "connected")
		p.subscription(ipcCommand{Cmd: "subscribe", ID: "a", RequestID: "sub", SubscriptionID: "watch", Category: ipcclient.CategoryMessage}, x)
		readQueued(t, p.ipc, "subscribed")
		w := waitRequest("wait")
		w.Generation = i
		if err := s.runAction(w, x, nil); err != nil {
			t.Fatal(err)
		}
		if e := readQueued(t, p.ipc, "action"); e.Status != "accepted" || x.messages.snapshot().Waiters != 1 {
			t.Fatal("未创建真实等待")
		}
		stopped := make(chan struct{})
		go func() { x.close(); close(stopped) }()
		x.close()
		<-stopped
		if e := readQueued(t, p.ipc, "action"); e.ErrorCode != "ACTION_CONNECTION_ENDED" || !e.Terminal {
			t.Fatal("等待未结束")
		}
		readQueued(t, p.ipc, "disconnected")
		if p.ipc.subscriptions != 0 || x.messages.snapshot().Waiters != 0 || x.observers.active.Load() || p.ipc.next().line != nil {
			t.Fatal("断开残留订阅、等待或重复事件")
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	after := runtime.NumGoroutine()
	t.Logf("20 轮并发关闭，协程数 %d → %d，订阅与等待归零", before, after)
	if after > before+2 {
		t.Fatal("协程未回收")
	}
}
