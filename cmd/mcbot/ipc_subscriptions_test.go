package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
)

func TestIPCSubscriptionRouting(t *testing.T) {
	// 独立的 763 对端观察真实切槽包后下发方块变化和位置校正。只有收到传送确认，
	// 才能断言收包循环已经处理本批帧，避免用短暂的静默作为取消成功的证据。
	acks := make(chan byte, 16)
	server := &testkit.MockServer{Addr: "127.0.0.1:0", OnServerboundFrame: func(c net.Conn, pkt []byte) {
		if len(pkt) == 2 && pkt[0] == 0 {
			acks <- pkt[1]
			return
		}
		if len(pkt) != 3 || pkt[0] != 0x28 || pkt[1] != 0 {
			return
		}
		slot := pkt[2]
		block := binary.BigEndian.AppendUint64([]byte{10, 0x0a}, uint64(slot)<<38|uint64(3)<<12|65)
		block = append(block, slot+11)
		pos := make([]byte, 36)
		pos[0], pos[1], pos[35] = 35, 0x3c, slot+40
		binary.BigEndian.PutUint64(pos[2:], math.Float64bits(float64(slot)+0.5))
		binary.BigEndian.PutUint64(pos[10:], math.Float64bits(65))
		binary.BigEndian.PutUint64(pos[18:], math.Float64bits(-3))
		_, _ = c.Write(append(block, pos...))
	}}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	c, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	send := func(cmd ipcCommand) {
		t.Helper()
		if err := c.SendCommand(cmd); err != nil {
			t.Fatal(err)
		}
	}
	var read func(name, req string) ipcEvent
	read = func(name, req string) ipcEvent {
		t.Helper()
		select {
		case ev, ok := <-c.Events():
			if ok && (ev.Event == "login" || ev.Event == "spawned" || ev.Event == "respawned") && ev.Event != name {
				return read(name, req)
			}
			if !ok || ev.Event != name || ev.RequestID != req {
				t.Fatalf("等待 %s/%s，实际 %s/%s，错误 %s，订阅 %s，通道可读 %v", name, req, ev.Event, ev.RequestID, ev.ErrorCode, ev.SubscriptionID, ok)
			}
			return ev
		case <-time.After(10 * time.Second):
			t.Fatalf("等待 %s/%s 超时", name, req)
			return ipcEvent{}
		}
	}
	read("ready", "")
	sub := ipcCommand{Cmd: "subscribe", ID: "a", SubscriptionID: "s", Category: ipcclient.CategoryBlockChange, RequestID: "early"}
	send(sub)
	if read("protocol_error", "early").ErrorCode != "ipc_negotiation_required" {
		t.Fatal("旧协议提前启用订阅")
	}
	send(ipcCommand{Cmd: "negotiate", RequestID: "hello", IPCVersions: []int{1}})
	read("negotiated", "hello")
	if err = c.SendCommand(sub); err != nil {
		t.Fatal(err)
	}
	if read("action_error", "early").ErrorCode != "ACTION_NOT_CONNECTED" {
		t.Fatal("未连接也接受了订阅")
	}
	spawn := func(id, req string) uint64 {
		t.Helper()
		send(ipcCommand{Cmd: "spawn", ID: id, Addr: server.BoundAddr().String(), Username: "stream" + id, RequestID: req, GameProtocol: 763})
		ev := read("connected", req)
		if ev.ID != id || ev.Generation == 0 {
			t.Fatal("连接代次缺失")
		}
		return ev.Generation
	}
	a, b := spawn("a", "start-a"), spawn("b", "start-b")
	change := func(cmd, id, req, sid, category string, gen uint64, code string) {
		t.Helper()
		send(ipcCommand{Cmd: cmd, ID: id, RequestID: req, SubscriptionID: sid, Category: category, Generation: gen})
		if code != "" {
			if ev := read("protocol_error", req); ev.ErrorCode != code || ev.Category != "" {
				t.Fatalf("错误归因 %s，实际 %s", code, ev.ErrorCode)
			}
			return
		}
		ev := read(cmd+"d", req)
		if ev.ID != id || ev.Generation != gen || ev.SubscriptionID != sid || (category != "" && ev.Category != category) {
			t.Fatalf("订阅归属错误 %+v", ev)
		}
	}
	const block, position = ipcclient.CategoryBlockChange, ipcclient.CategoryPositionCorrection
	stimulate := func(id string, gen uint64, slot byte, expected map[string]string) {
		t.Helper()
		send(ipcCommand{Cmd: "switch_item", ID: id, Slot: int16(slot)})
		select {
		case ack := <-acks:
			if ack != slot+40 {
				t.Fatalf("对端未确认本次校正 %d", ack)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("对端未观察到切槽或传送确认")
		}
		for len(expected) > 0 {
			e := read("telemetry", "")
			if e.ID != id || e.Generation != gen || expected[e.SubscriptionID] != e.Category || e.Category == "" {
				t.Fatalf("跨连接、错类或重复事件 %+v", e)
			}
			delete(expected, e.SubscriptionID)
			switch e.Category {
			case block:
				want := ipcclient.BlockChange{X: int32(slot), Y: 65, Z: 3, StateID: int64(slot) + 11}
				if e.Block == nil || *e.Block != want || e.Position != nil {
					t.Fatalf("方块广播内容错误 %+v", e.Block)
				}
			case position:
				want := ipcclient.PositionCorrection{X: float64(slot) + 0.5, Y: 65, Z: -3}
				if e.Position == nil || *e.Position != want || e.Block != nil {
					t.Fatalf("位置校正内容错误 %+v", e.Position)
				}
			}
		}
		send(ipcCommand{Cmd: "ping", RequestID: "barrier"})
		read("pong", "barrier")
	}
	stimulate("a", a, 1, nil)
	change("subscribe", "a", "bad", "s", "unknown", a, "ipc_invalid_field")
	change("subscribe", "a", "block", "s", block, a, "")
	change("subscribe", "a", "repeat", "s", block, a, "")
	change("subscribe", "a", "conflict", "s", position, a, "subscription_conflict")
	change("subscribe", "a", "another", "other", block, a, "")
	change("subscribe", "a", "position", "pos", position, a, "")
	change("subscribe", "b", "second", "s", block, b, "")
	stimulate("a", a, 2, map[string]string{"s": block, "other": block, "pos": position})
	change("unsubscribe", "a", "cancel", "s", "", a, "")
	change("unsubscribe", "a", "twice", "s", "", a, "subscription_not_found")
	stimulate("a", a, 3, map[string]string{"other": block, "pos": position})
	stimulate("b", b, 4, map[string]string{"s": block})
	send(ipcCommand{Cmd: "disconnect", ID: "a"})
	if read("disconnected", "start-a").Generation != a {
		t.Fatal("断开代次不符")
	}
	next := spawn("a", "start-new")
	if next == a {
		t.Fatal("重新登录未换代")
	}
	stimulate("a", next, 5, nil)
	change("subscribe", "a", "again", "s", block, next, "")
	change("unsubscribe", "a", "stale", "s", "", a, "ipc_generation_mismatch")
	stimulate("a", next, 6, map[string]string{"s": block})
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	left := map[string]uint64{"start-new": next, "start-b": b}
	for range 2 {
		ev, ok := <-c.Events()
		if !ok || ev.Event != "disconnected" || ev.Generation == 0 || left[ev.RequestID] != ev.Generation {
			t.Fatalf("收尾事件错序或跨代 %+v", ev)
		}
		delete(left, ev.RequestID)
	}
	last := read("exiting", "")
	if last.Queue == nil || last.Queue.PeakTelemetry < 1 || last.Queue.PeakTelemetry > 3 || last.Queue.Coalesced != 0 || last.Queue.Discarded != 0 || last.Queue.PeakControlFrames > ipcControlFrames {
		t.Fatalf("队列统计错误 %+v", last.Queue)
	}
	if _, ok := <-c.Events(); ok {
		t.Fatal("退出后出现迟到事件")
	}
}

func TestIPCSubscriptionLimitsAndCleanup(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	q := p.ipc
	var bots []*ipcBot
	for i := range ipcMaxSubscriptions / ipcMaxSubscriptionsPerBot {
		x := &ipcBot{process: p, b: &bot.Bot{}, generation: uint64(i + 1)}
		bots = append(bots, x)
		for k := range ipcMaxSubscriptionsPerBot {
			cmd := ipcCommand{Cmd: "subscribe", ID: fmt.Sprint(i), RequestID: "reg", SubscriptionID: fmt.Sprint(k), Category: ipcclient.CategoryBlockChange}
			p.subscription(cmd, x)
			readQueued(t, q, "subscribed")
		}
		if i == 0 {
			p.subscription(ipcCommand{Cmd: "subscribe", ID: "0", RequestID: "full", SubscriptionID: "extra", Category: ipcclient.CategoryBlockChange}, x)
			if readQueued(t, q, "protocol_error").ErrorCode != "subscription_limit" {
				t.Fatal("单个连接的订阅数未受限制")
			}
		}
		x.blockChanged(1, 2, 3, 4)
	}
	p.subscription(ipcCommand{Cmd: "subscribe", ID: "next", RequestID: "full", SubscriptionID: "s", Category: ipcclient.CategoryBlockChange}, &ipcBot{b: &bot.Bot{}, process: p})
	if readQueued(t, q, "protocol_error").ErrorCode != "subscription_limit" || q.telemetry.Len() != ipcMaxSubscriptions {
		t.Fatal("进程订阅数未受限制")
	}
	for _, x := range bots {
		x.detachObservers()
	}
	if q.subscriptions != 0 || q.telemetry.Len() != 0 || q.stats.PeakTelemetry != ipcMaxSubscriptions || q.stats.Discarded != ipcMaxSubscriptions {
		t.Fatalf("清理后有残留 %+v", q.stats)
	}
	for _, cmd := range []ipcCommand{
		{Cmd: "subscribe", ID: strings.Repeat("b", 129), RequestID: "r", SubscriptionID: "s", Category: ipcclient.CategoryBlockChange},
		{Cmd: "subscribe", ID: "a", RequestID: "r", SubscriptionID: strings.Repeat("雪", 43), Category: ipcclient.CategoryBlockChange},
		{Cmd: "unsubscribe", ID: "a", SubscriptionID: "s"},
		{Cmd: "ping", SubscriptionID: "s"},
		{Cmd: "quit", Category: "unexpected"},
	} {
		if err := (&ipcSession{negotiatedVersion: 1}).validate(cmd); err == nil || err.ErrorCode != "ipc_invalid_field" {
			t.Fatalf("非法字段未拒绝 %s", cmd.Cmd)
		}
	}
}

func TestIPCSlowOutputDoesNotBlockKeepAlive(t *testing.T) {
	// 写端暂停期间连续下发 4096 个方块变更，再用独立的 763 心跳确认收包循环仍在运行。
	const samples = 4096
	reply := make(chan struct{}, 1)
	challenge := []byte{0, 0, 0, 0, 0, 0, 1, 42}
	server := &testkit.MockServer{Addr: "127.0.0.1:0", OnServerboundFrame: func(c net.Conn, pkt []byte) {
		if len(pkt) == 9 && pkt[0] == 0x12 && bytes.Equal(pkt[1:], challenge) {
			select {
			case reply <- struct{}{}:
			default:
			}
		}
		if !bytes.Equal(pkt, []byte{0x28, 0, 4}) {
			return
		}
		var frames []byte
		for i := range samples {
			frames = append(frames, 10, 0x0a)
			frames = binary.BigEndian.AppendUint64(frames, uint64(i%8)<<38|65)
			frames = append(frames, byte(i%100))
		}
		frames = append(frames, 9, 0x23)
		_, _ = c.Write(append(frames, challenge...))
	}}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p := newTestIPCOutput(t, io.Discard)
	s := newIPCSession()
	s.ctx, s.negotiatedVersion = p.ctx, 1
	x := p.spawn(s, ipcCommand{Cmd: "spawn", ID: "b", Username: "slow", Addr: server.BoundAddr().String(), GameProtocol: 763}, false, 1)
	if x == nil {
		t.Fatal("回环连接失败")
	}
	defer x.close()
	p.subscription(ipcCommand{Cmd: "subscribe", ID: "b", RequestID: "sub", SubscriptionID: "s", Category: ipcclient.CategoryBlockChange}, x)
	if err := s.runAction(ipcCommand{Cmd: "switch_item", ID: "b", Slot: 4, RequestID: "switch"}, x, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reply:
	case <-time.After(8 * time.Second):
		t.Fatal("没有读取任何 IPC 输出时，服务端未收到末尾心跳的回应")
	}
	x.workers.Wait()
	q := p.ipc
	readQueued(t, q, "connected")
	readQueued(t, q, "login")
	readQueued(t, q, "subscribed")
	accepted, terminal := readQueued(t, q, "action"), readQueued(t, q, "action")
	ev := readQueued(t, q, "telemetry")
	if accepted.Status != "accepted" || accepted.RequestID != "switch" || !terminal.Terminal || terminal.RequestID != "switch" || terminal.Status != "completed" ||
		ev.Block == nil || ev.Block.X != 7 || ev.Block.StateID != 95 || ev.Coalesced != samples-1 || q.snapshot().PeakTelemetry != 1 {
		t.Fatalf("恢复读取后终态或合并统计错误 %+v %+v %+v", accepted, terminal, ev)
	}
	x.close()
	readQueued(t, q, "disconnected")
	if q.subscriptions != 0 || q.next().line != nil {
		t.Fatal("断线没有回收订阅")
	}
}

func TestIPCOutputActionAdmission(t *testing.T) {
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p := newTestIPCOutput(t, io.Discard)
	s := newIPCSession()
	s.ctx, s.negotiatedVersion = p.ctx, 1
	x := p.spawn(s, ipcCommand{Cmd: "spawn", ID: "b", Username: "admit", Addr: server.BoundAddr().String(), GameProtocol: 763}, false, 1)
	if x == nil {
		t.Fatal("回环连接失败")
	}
	defer x.close()
	q := p.ipc
	readQueued(t, q, "connected")
	readQueued(t, q, "login")
	executed := make(chan struct{}, 2)
	actions := ipcActionSet{"switch_item": {run: func(ipcCall) error {
		executed <- struct{}{}
		return nil
	}}}

	// 控制帧满载，受理回执等到有空位时，动作已经超过截止时间。
	for range ipcControlFrames {
		p.emit(ipcEvent{Event: "pong"})
	}
	cmd := ipcCommand{Cmd: "switch_item", ID: "b", RequestID: "late", TimeoutMS: 10}
	unblocked := make(chan struct{})
	go func() {
		defer close(unblocked)
		for {
			x.actions.mu.Lock()
			action := x.actions.pending["late"]
			x.actions.mu.Unlock()
			if action != nil {
				time.Sleep(time.Until(action.deadline) + time.Millisecond)
				q.next()
				q.next()
				return
			}
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	if err := x.startAsyncAction(cmd, actions); err != nil {
		t.Fatal(err)
	}
	<-unblocked
	x.workers.Wait()
	for range ipcControlFrames - 2 {
		readQueued(t, q, "pong")
	}
	ack, end := readQueued(t, q, "action"), readQueued(t, q, "action")
	if ack.Status != "accepted" || end.Status != "timeout" || !end.Terminal || len(executed) != 0 || q.next().line != nil {
		t.Errorf("受理超时后动作执行 %d 次，状态 %s/%s", len(executed), ack.Status, end.Status)
	}

	// 编码后的受理回执超限时，不能继续向游戏服务端发出本次操作。
	cmd.RequestID, cmd.TimeoutMS = strings.Repeat("<", 400000), 0
	if err := x.startAsyncAction(cmd, actions); err != nil {
		t.Fatal(err)
	}
	x.workers.Wait()
	if p.exit() == nil || p.exit().reason != "output_frame_too_large" || len(executed) != 0 || len(x.actions.pending) != 0 {
		t.Fatal("受理回执无法入队后仍执行了动作或残留待处理请求")
	}
}

func TestIPCSubscriptionConcurrentCancellation(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	x := &ipcBot{b: &bot.Bot{}, process: p, generation: 1}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for n := int32(0); ; n++ {
			select {
			case <-stop:
				return
			default:
				x.blockChanged(n, 1, 2, 3)
			}
		}
	}()
	defer func() { close(stop); wg.Wait() }()
	for range 256 {
		c := ipcCommand{Cmd: "subscribe", ID: "b", RequestID: "s", SubscriptionID: "observer", Category: ipcclient.CategoryBlockChange}
		p.subscription(c, x)
		readQueued(t, p.ipc, "subscribed")
		x.blockChanged(1, 2, 3, 4)
		c.Cmd = "unsubscribe"
		p.subscription(c, x)
		readQueued(t, p.ipc, "unsubscribed")
		if p.ipc.next().line != nil {
			t.Fatal("取消确认后仍有排队样本")
		}
	}
}

func BenchmarkIPCSubscriptionPerBot(b *testing.B) {
	p := newTestIPCOutput(b, io.Discard)
	cmd := ipcCommand{Cmd: "subscribe", ID: "b", RequestID: "r", SubscriptionID: "one", Category: ipcclient.CategoryBlockChange}
	b.ReportAllocs()
	for b.Loop() {
		x := &ipcBot{process: p, generation: 1, b: &bot.Bot{}}
		p.subscription(cmd, x)
		p.ipc.next()
		x.blockChanged(1, 2, 3, 4)
		x.detachObservers()
	}
}

func BenchmarkIPCTelemetry(b *testing.B) {
	for _, name := range []string{"disabled", "coalesced", "delivered"} {
		b.Run(name, func(b *testing.B) {
			p := newTestIPCOutput(b, io.Discard)
			x := &ipcBot{process: p, generation: 1, b: &bot.Bot{}}
			if name != "disabled" {
				p.subscription(ipcCommand{Cmd: "subscribe", ID: "a", RequestID: "r", SubscriptionID: "s", Category: ipcclient.CategoryBlockChange}, x)
				p.ipc.next()
			}
			b.ReportAllocs()
			for b.Loop() {
				x.blockChanged(1, 2, 3, 4)
				if name == "delivered" {
					p.ipc.next()
				}
			}
		})
	}
}
