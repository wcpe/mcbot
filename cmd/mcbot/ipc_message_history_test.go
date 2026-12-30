package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/session"
)

func messageWindow(t *testing.T, c *ipcclient.Client, id string, gen uint64) ipcclient.MessageHistory {
	t.Helper()
	messageSend(t, c, ipcCommand{Cmd: "capabilities", ID: id, RequestID: "snapshot", RequiredActions: []string{"wait_message"}})
	e := messageNext(t, c, "capabilities", id)
	if e.Generation != gen || e.Capabilities == nil || e.Capabilities.MessageHistory == nil {
		t.Fatal("消息窗口或代次缺失")
	}
	return *e.Capabilities.MessageHistory
}

func expectMessageAction(t *testing.T, c *ipcclient.Client, cmd ipcCommand, status, code string) *ipcclient.Message {
	t.Helper()
	e := messageNext(t, c, "action", cmd.ID)
	if e.Action != cmd.Cmd || e.RequestID != cmd.RequestID || e.Status != status || e.Terminal != (status != "accepted") ||
		e.Generation != cmd.Generation || e.ErrorCode != code || (e.Message != nil) != (cmd.Cmd == "wait_message" && status == "completed") {
		t.Fatalf("请求 %s 期望 %s/%s，实际 %s %s/%s，代次 %d", cmd.RequestID, status, code, e.Action, e.Status, e.ErrorCode, e.Generation)
	}
	return e.Message
}

func startMessageWait(t *testing.T, c *ipcclient.Client, cmd ipcCommand) {
	t.Helper()
	messageSend(t, c, cmd)
	expectMessageAction(t, c, cmd, "accepted", "")
}

func waitRequest(req string) ipcCommand {
	return ipcCommand{Cmd: "wait_message", ID: "a", Generation: 1, RequestID: req, TimeoutMS: 3000,
		MessageKind: "system", Text: "E2E_READY:demo", LiteralOnly: true, SpawnRound: 1}
}

func TestIPCMessagePassiveEarly(t *testing.T) {
	for _, proto := range []int32{763, 767} {
		t.Run(strconv.Itoa(int(proto)), func(t *testing.T) {
			c, ln := lifecycleClient(t)
			a := messageConnect(t, c, ln, "a", proto, 1)
			b := messageConnect(t, c, ln, "b", proto, 1)
			req := waitRequest("early")
			// 独立对端抢在出生、订阅及等待之前下发，既没有客户端请求也没有业务请求号。
			lifecycleWrite(t, b, systemSample(proto, req.Text, false))
			messageFence(t, b, proto)
			lifecycleWrite(t, a, systemSample(proto, "E2E_READY:wrong", false))
			lifecycleWrite(t, a, systemSample(proto, req.Text, true))
			lifecycleWrite(t, a, systemSample(proto, req.Text, false))
			messageFence(t, a, proto)
			pos := make([]byte, 35)
			pos[0], pos[34] = 0x3c, 9
			if proto == 767 {
				pos[0] = 0x40
			}
			binary.BigEndian.PutUint64(pos[9:], math.Float64bits(66))
			lifecycleWrite(t, a, pos)
			if !bytes.Equal(configFrame(t, a.r), []byte{0, 9}) {
				t.Fatal("对端未收到首次定位确认")
			}
			lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
			win := messageWindow(t, c, "a", 1)
			if win.Cursor != 3 || win.OldestCursor != 1 || win.Retained != 3 || win.Waiters != 0 || win.MaxMessages != 128 || win.MaxBytes != 256<<10 || win.MaxWaiters != 32 {
				t.Fatal("未预先保存本代的独立窗口")
			}
			zero := uint64(0)
			req.AfterCursor = &zero
			startMessageWait(t, c, req)
			msg := expectMessageAction(t, c, req, "completed", "")
			if msg.Cursor != 3 || msg.Text != req.Text || msg.Kind != "system" || msg.SpawnRound != 1 || msg.Component != nil || !msg.Literal {
				t.Fatal("错误场景、动作栏或其他 Bot 命中等待")
			}
			req.RequestID = "same-time"
			req.AfterCursor = nil
			req.SinceMS = &msg.ReceivedAtMS
			startMessageWait(t, c, req)
			if got := expectMessageAction(t, c, req, "completed", ""); got.Cursor != 3 {
				t.Fatal("时间起点应包含同一毫秒")
			}
			req = waitRequest("after")
			req.AfterCursor = &msg.Cursor
			startMessageWait(t, c, req)
			other := waitRequest("future")
			other.Text, other.Contains = "", "READY:demo"
			startMessageWait(t, c, other)
			if w := messageWindow(t, c, "a", 1); w.Waiters != 2 {
				t.Fatal("游标之前的同名消息被重复使用")
			}
			lifecycleWrite(t, b, systemSample(proto, req.Text, false))
			messageFence(t, b, proto)
			lifecycleWrite(t, a, systemSample(proto, req.Text, false))
			lifecycleWrite(t, a, systemSample(proto, req.Text, false))
			seen := map[string]bool{}
			for range 2 {
				e := messageNext(t, c, "action", "a")
				if e.RequestID != "after" && e.RequestID != "future" || seen[e.RequestID] || !e.Terminal || e.Status != "completed" || e.Message == nil || e.Message.Cursor != 4 {
					t.Fatal("多等待者漏收、重复交付或匹配了后续消息")
				}
				seen[e.RequestID] = true
			}
			messageFence(t, a, proto)
			if w := messageWindow(t, c, "a", 1); w.Waiters != 0 || w.Cursor != 5 {
				t.Fatal("命中后等待者未清理")
			}
			for i, id := range []string{"a", "b"} {
				messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: id})
				lifecycleNext(t, c, "disconnected", id, 1, uint64(4-i), 0)
			}
			lifecycleQuit(t, c)
		})
	}
}

func TestIPCMessageTimeoutCancelReconnect(t *testing.T) {
	c, ln := lifecycleClient(t)
	a := messageConnect(t, c, ln, "a", 763, 1)
	req := waitRequest("missing")
	req.TimeoutMS = 100
	startMessageWait(t, c, req)
	expectMessageAction(t, c, req, "timeout", "ACTION_TIMEOUT")
	if messageWindow(t, c, "a", 1).Waiters != 0 {
		t.Fatal("超时仍有等待者")
	}
	req = waitRequest("same")
	startMessageWait(t, c, req)
	cancel := ipcCommand{Cmd: "cancel", ID: "a", Generation: 1, RequestID: "stop", TargetRequestID: "same"}
	messageSend(t, c, cancel)
	expectMessageAction(t, c, cancel, "accepted", "")
	expectMessageAction(t, c, req, "cancelled", "ACTION_CANCELLED")
	expectMessageAction(t, c, cancel, "completed", "")
	lifecycleWrite(t, a, systemSample(763, req.Text, false))
	messageFence(t, a, 763)
	if messageWindow(t, c, "a", 1).Waiters != 0 {
		t.Fatal("取消未回收")
	}
	closeReq := waitRequest("offline")
	startMessageWait(t, c, closeReq)
	a.Close()
	expectMessageAction(t, c, closeReq, "cancelled", "ACTION_CONNECTION_ENDED")
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	a = messageConnect(t, c, ln, "a", 763, 2)
	if w := messageWindow(t, c, "a", 2); w.Waiters != 0 || w.Cursor != 0 || w.Retained != 0 {
		t.Fatal("重连继承了旧数据")
	}
	messageSend(t, c, req)
	if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "ipc_generation_mismatch" || e.Generation != 2 {
		t.Fatal("旧代次仍可登记等待")
	}
	zero := uint64(0)
	req.Generation, req.AfterCursor = 2, &zero
	startMessageWait(t, c, req)
	messageSend(t, c, cancel)
	if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "ipc_generation_mismatch" || e.Generation != 2 {
		t.Fatal("旧取消终止了新请求")
	}
	if w := messageWindow(t, c, "a", 2); w.Waiters != 1 {
		t.Fatal("旧代次匹配到同名等待")
	}
	lifecycleWrite(t, a, systemSample(763, req.Text, false))
	if got := expectMessageAction(t, c, req, "completed", ""); got.Cursor != 1 {
		t.Fatal("新连接未从首条开始")
	}
	req.RequestID = "quit"
	req.AfterCursor = nil
	startMessageWait(t, c, req)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	expectMessageAction(t, c, req, "cancelled", "ACTION_CONNECTION_ENDED")
	lifecycleNext(t, c, "disconnected", "a", 2, 3, 0)
	lifecycleQuit(t, c)
}

func TestIPCMessageCursorEvictionAndRounds(t *testing.T) {
	c, ln := lifecycleClient(t)
	a := messageConnect(t, c, ln, "a", 763, 1)
	lifecyclePosition(t, a, 1)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	req := waitRequest("expired")
	for i := 0; i < messageHistoryCount+2; i++ {
		lifecycleWrite(t, a, systemSample(763, req.Text, false))
	}
	messageFence(t, a, 763)
	win := messageWindow(t, c, "a", 1)
	if win.Retained != 128 || win.OldestCursor != 3 || win.Cursor != 130 {
		t.Fatal("历史条数上限无效")
	}
	zero := uint64(0)
	req.AfterCursor = &zero
	startMessageWait(t, c, req)
	expectMessageAction(t, c, req, "failed", "MESSAGE_CURSOR_EXPIRED")
	future := win.Cursor + 1
	req.RequestID, req.AfterCursor = "future", &future
	startMessageWait(t, c, req)
	expectMessageAction(t, c, req, "failed", "MESSAGE_CURSOR_INVALID")
	after := win.OldestCursor - 1
	req.RequestID, req.AfterCursor = "retained", &after
	startMessageWait(t, c, req)
	if got := expectMessageAction(t, c, req, "completed", ""); got.Cursor != 3 {
		t.Fatal("最早保留的游标未命中")
	}
	lifecycleRespawn(t, a)
	lifecycleWrite(t, a, systemSample(763, req.Text, false))
	lifecyclePosition(t, a, 2)
	lifecycleNext(t, c, "respawned", "a", 1, 4, 2)
	req.RequestID, req.SpawnRound = "new-round", 2
	cursor := uint64(10)
	req.AfterCursor = &cursor
	startMessageWait(t, c, req)
	if got := expectMessageAction(t, c, req, "completed", ""); got.Cursor != 131 || got.SpawnRound != 2 {
		t.Fatal("上一轮同名消息误命中")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 1, 5, 0)
	lifecycleQuit(t, c)
}

func TestIPCMessageWindowLimits(t *testing.T) {
	x := &ipcBot{}
	msg := bot.ReceivedMessage{Message: session.Message{Text: strings.Repeat("x", ipcMessageTextBytes), Kind: session.MessageSystem, Component: json.RawMessage(`"hidden"`)}, SpawnRound: 1}
	for i := 1; i <= 32; i++ {
		msg.Cursor = uint64(i)
		msg.ReceivedAtMS = int64(i)
		x.receivedMessage(msg)
	}
	h := &x.messages
	if w := h.snapshot(); w.OldestCursor != 29 || w.Retained != 4 || h.bytes != messageHistoryBytes {
		t.Fatal("历史字节上限未生效")
	}
	for _, entry := range h.entries {
		if entry != nil && entry.Component != nil {
			t.Fatal("消息历史保留了原文组件")
		}
	}
	msg.Text += "x"
	msg.Cursor = 33
	x.receivedMessage(msg)
	if h.bytes != messageHistoryBytes || h.entries[(h.head+h.size-1)%messageHistoryCount].Text != "" {
		t.Fatal("超大消息被截断后用于匹配")
	}
	at := int64(28)
	deadline := time.Now().Add(5 * time.Second)
	if _, e := h.register(ipcCommand{SinceMS: &at, Contains: "x"}, deadline); e == nil || e.code != "MESSAGE_CURSOR_EXPIRED" {
		t.Fatal("过期时间起点未拒绝")
	}
	var waiters []*ipcMessageWait
	for range messageWaitLimit {
		w, err := h.register(ipcCommand{Text: "new"}, deadline)
		if err != nil {
			t.Fatal(err)
		}
		waiters = append(waiters, w)
	}
	if _, err := h.register(ipcCommand{Text: "last"}, deadline); err == nil || err.code != "MESSAGE_WAIT_LIMIT" {
		t.Fatal("等待者无上限")
	}
	for _, w := range waiters {
		h.release(w)
	}
	h.clear()
	if h.entries != nil || h.waiting != nil || h.bytes != 0 || h.cursor != 0 {
		t.Fatal("窗口仍保留过期记录")
	}
}

func TestIPCMessageRegistrationRace(t *testing.T) {
	var h ipcMessageHistory
	deadline := time.Now().Add(10 * time.Second)
	for i := uint64(0); i < 500; i++ {
		done := make(chan struct{})
		go func(seq uint64) {
			h.add(ipcclient.Message{Cursor: seq, Kind: "system", Text: "ready", Literal: true})
			close(done)
		}(i + 1)
		w, err := h.register(ipcCommand{AfterCursor: &i, Text: "ready"}, deadline)
		if err != nil {
			t.Fatal(err)
		}
		<-done
		select {
		case <-w.ready:
			if got := h.release(w); got == nil || got.Cursor != i+1 {
				t.Fatal("游标错位")
			}
		default:
			t.Fatal("回看和登记之间漏掉了消息")
		}
	}
}

func TestIPCMessageFilterValidation(t *testing.T) {
	s := newIPCSession()
	cmd := waitRequest("q")
	if e := s.validate(cmd); e == nil || e.ErrorCode != "ipc_negotiation_required" {
		t.Fatal("未协商也能等待消息")
	}
	s.negotiatedVersion = 1
	for _, change := range []func(*ipcCommand){
		func(c *ipcCommand) { c.Generation = 0 }, func(c *ipcCommand) { c.RequestID = " " },
		func(c *ipcCommand) { c.Text = "" }, func(c *ipcCommand) { c.Contains = "private-fixture" },
		func(c *ipcCommand) { c.SinceMS = new(int64); c.AfterCursor = new(uint64) },
		func(c *ipcCommand) { c.MessageKind = "private-fixture" },
		func(c *ipcCommand) { c.TimeoutMS = -1 }, func(c *ipcCommand) { c.Cmd = "ping" },
		func(c *ipcCommand) { c.IncludeComponent = true }, func(c *ipcCommand) { c.Text = strings.Repeat("字", 342) },
	} {
		a := cmd
		change(&a)
		e := s.validate(a)
		if e == nil || e.ErrorCode != "ipc_invalid_field" || strings.Contains(e.Error, "private-fixture") {
			t.Fatal("错误的过滤字段未拒绝或被回显")
		}
	}
}

func TestIPCMessageCancelMatchRace(t *testing.T) {
	c, ln := lifecycleClient(t)
	a := messageConnect(t, c, ln, "a", 763, 1)
	for i := range 20 {
		req := waitRequest("race" + strconv.Itoa(i))
		startMessageWait(t, c, req)
		stop := ipcCommand{Cmd: "cancel", ID: "a", Generation: 1, RequestID: "stop" + strconv.Itoa(i), TargetRequestID: req.RequestID}
		// 两条独立管道同时产生竞争，先后顺序不固定，但每个请求只允许一个终态。
		sent := make(chan error, 1)
		go func() { sent <- c.SendCommand(stop) }()
		lifecycleWrite(t, a, systemSample(763, req.Text, false))
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		var target, cancel string
		var accepted bool
		for range 3 {
			e := messageNext(t, c, "action", "a")
			switch e.RequestID {
			case req.RequestID:
				if !e.Terminal || target != "" || (e.Status == "completed") != (e.Message != nil) {
					t.Fatal("目标请求终态错误")
				}
				target = e.Status
			case stop.RequestID:
				if e.Status == "accepted" && !accepted && !e.Terminal {
					accepted = true
					continue
				}
				if !accepted || !e.Terminal || cancel != "" {
					t.Fatal("取消请求缺少受理或终态错误")
				}
				cancel = e.Status
			default:
				t.Fatal("其他请求残留")
			}
		}
		if !(target == "completed" && cancel == "failed" || target == "cancelled" && cancel == "completed") {
			t.Fatalf("匹配与取消结果不一致 %s %s", target, cancel)
		}
		messageFence(t, a, 763)
		if messageWindow(t, c, "a", 1).Waiters != 0 {
			t.Fatal("竞争后存在残留等待者")
		}
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	lifecycleQuit(t, c)
}

func TestIPCMessageNoHiddenMatch(t *testing.T) {
	c, ln := lifecycleClient(t)
	a := messageConnect(t, c, ln, "a", 763, 1)
	req := waitRequest("literal")
	startMessageWait(t, c, req)
	for _, raw := range []string{`{"translate":"E2E_READY:demo"}`, `{"text":"other","hoverEvent":{"action":"show_text","value":"E2E_READY:demo"}}`} {
		payload := append(binary.AppendUvarint([]byte{0x64}, uint64(len(raw))), raw...)
		lifecycleWrite(t, a, append(payload, 0))
	}
	messageFence(t, a, 763)
	if messageWindow(t, c, "a", 1).Waiters != 1 {
		t.Fatal("翻译键或悬停文本命中纯文本条件")
	}
	lifecycleWrite(t, a, systemSample(763, req.Text, false))
	if m := expectMessageAction(t, c, req, "completed", ""); m.Cursor != 3 || !m.Literal {
		t.Fatal("字面值等待错误")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	lifecycleQuit(t, c)
}

func BenchmarkIPCMessageHistory(b *testing.B) {
	for _, n := range []int{0, 4, messageWaitLimit} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			var h ipcMessageHistory
			for range n {
				if _, err := h.register(ipcCommand{Contains: "never"}, time.Now().Add(time.Hour)); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.add(ipcclient.Message{Cursor: uint64(i + 1), Text: "普通文本", Kind: "system", Literal: true})
			}
			b.StopTimer()
			if h.size > messageHistoryCount || h.bytes > messageHistoryBytes {
				b.Fatal("消息窗口超出限额")
			}
		})
	}
}
