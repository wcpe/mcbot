package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

func payloadAction(t *testing.T, c *ipcclient.Client, cmd ipcCommand, code string) {
	t.Helper()
	messageSend(t, c, cmd)
	expectMessageAction(t, c, cmd, "accepted", "")
	status := "completed"
	if code != "" {
		status = "failed"
	}
	expectMessageAction(t, c, cmd, status, code)
}

func payloadWatch(t *testing.T, c *ipcclient.Client, gen uint64, sid string) ipcCommand {
	t.Helper()
	sub := ipcCommand{Cmd: "subscribe", Generation: gen, ID: "a", RequestID: "watch-" + sid, SubscriptionID: sid, Category: "payload", Channel: "demo:reply"}
	messageSend(t, c, sub)
	if ev := messageNext(t, c, "subscribed", "a"); ev.Channel != sub.Channel || ev.Generation != gen || ev.SubscriptionID != sid || ev.DataBase64 != nil {
		t.Fatal("订阅回执缺失、归属错误或夹带数据")
	}
	return sub
}

func TestIPCPayloadEnvelope(t *testing.T) {
	s := newIPCSession()
	valid := ipcCommand{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "register", Channel: "demo:reply"}
	if e := s.validate(valid); e == nil || e.ErrorCode != "ipc_negotiation_required" {
		t.Fatal("插件消息操作必须先协商")
	}
	s.negotiatedVersion = 1
	if e := s.validate(valid); e != nil {
		t.Fatal(e.ErrorCode)
	}
	empty := ""
	for _, change := range []func(*ipcCommand){
		func(c *ipcCommand) { c.Cmd = "ping" },
		func(c *ipcCommand) { c.Cmd = "send_payload" },
		func(c *ipcCommand) { c.DataBase64 = &empty },
		func(c *ipcCommand) { c.Generation = 0 },
		func(c *ipcCommand) { c.RequestID = " " },
		func(c *ipcCommand) { c.RequestID = strings.Repeat("字", 43) },
		func(c *ipcCommand) { c.ID = "" },
		func(c *ipcCommand) { c.Category = "payload" },
		func(c *ipcCommand) { c.Cmd, c.Category, c.SubscriptionID = "subscribe", "message", "sub" },
		func(c *ipcCommand) {
			c.Cmd, c.Category, c.SubscriptionID, c.Generation = "subscribe", "payload", "sub", 0
		},
	} {
		bad := valid
		change(&bad)
		if e := s.validate(bad); e == nil || e.ErrorCode != "ipc_invalid_field" {
			t.Fatal("缺少必填字段或跨命令复用字段未被拒绝")
		}
	}
	for _, ch := range []string{"", "abc", ":x", "a:", "a:b:c", "A:b", "a:b\x00x:y", "a: ", "a:中文", "minecraft:register", "minecraft:unregister", "a:" + strings.Repeat("a", 127)} {
		bad := valid
		bad.Channel = ch
		if e := s.validate(bad); e == nil || e.ErrorCode != "ipc_invalid_field" || strings.Contains(e.Error, "minecraft:") {
			t.Fatal("非法或保留频道未安全拒绝")
		}
	}
	if !validPayloadChannel("a:"+strings.Repeat("a", 126)) || !validPayloadChannel("a-b.x_1:path/seg") {
		t.Fatal("边界频道或带斜杠路径被拒绝")
	}
}

func TestIPCPayloadBatchOrder(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 763, 1)
	data := "AP+A"
	cmds := []ipcCommand{
		{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "in", Channel: "demo:reply"},
		{Cmd: "send_payload", ID: "a", Generation: 1, RequestID: "tx", Channel: "demo:req", DataBase64: &data},
		{Cmd: "unregister_channel", ID: "a", Generation: 1, RequestID: "out", Channel: "demo:reply"},
	}
	// 先连续写完三条命令，不借助逐次读取终态来强制顺序。
	for _, cmd := range cmds {
		messageSend(t, c, cmd)
	}
	for _, frame := range []string{
		"\x0d\x12minecraft:registerdemo:reply\x00",
		"\x0d\x08demo:req\x00\xff\x80",
		"\x0d\x14minecraft:unregisterdemo:reply\x00",
	} {
		if !bytes.Equal(configFrame(t, p.r), []byte(frame)) {
			t.Fatal("注册、发送、注销的实际游戏帧乱序或内容错误")
		}
	}
	for _, cmd := range cmds {
		expectMessageAction(t, c, cmd, "accepted", "")
		expectMessageAction(t, c, cmd, "completed", "")
	}
}

func TestIPCPayloadWireLimits(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 763, 1)
	send := ipcCommand{Cmd: "send_payload", ID: "a", Generation: 1, Channel: "demo:req"}
	for i, bad := range []string{"AB==", "AAB=", "AA", "____", "A===", "AA==\r\n\r\n", "b2s=AAAA", "bad value",
		base64.StdEncoding.EncodeToString(make([]byte, 32768)), base64.StdEncoding.EncodeToString(make([]byte, 32769)),
		strings.Repeat("a", 43696)} {
		send.RequestID, send.DataBase64 = "bad-"+strconv.Itoa(i), &bad
		payloadAction(t, c, send, "ACTION_INVALID_ARGUMENT")
	}
	// 首个真正到达对端的包必须是完整边界请求。任何错误请求漏发都会破坏这里的顺序。
	raw := bytes.Repeat([]byte{0, 0xff, 0x80, 1}, 8192)[:32767]
	encoded := base64.StdEncoding.EncodeToString(raw)
	send.RequestID, send.DataBase64 = "full", &encoded
	payloadAction(t, c, send, "")
	want := append([]byte("\x0d\x08demo:req"), raw...)
	if n, err := binary.ReadUvarint(p.r); err != nil || int(n) != len(want) {
		t.Fatalf("上行帧长度不符 %d %v", n, err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(p.r, got); err != nil || !bytes.Equal(got, want) {
		t.Fatal("上行原始数据被截断或改写")
	}
	messageSend(t, c, send)
	if e := messageNext(t, c, "action_error", "a"); e.ErrorCode != "DUPLICATE_REQUEST_ID" || e.DataBase64 != nil {
		t.Fatal("完成后重复请求被再次执行或错误事件泄露正文")
	}
	payloadWatch(t, c, 1, "in")
	payloadAction(t, c, ipcCommand{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "reg", Channel: "demo:reply"}, "")
	if !bytes.Equal(configFrame(t, p.r), []byte("\x0d\x12minecraft:registerdemo:reply\x00")) {
		t.Fatal("重复请求未隔离或频道声明错误")
	}
	down := bytes.Repeat([]byte{0x82, 0, 0xfe, 0x31}, 1<<18)
	lifecycleWrite(t, p, append([]byte("\x17\x0ademo:reply"), down...))
	e := messageNext(t, c, "payload", "a")
	if e.Generation != 1 || e.SubscriptionID != "in" || e.Channel != "demo:reply" || e.RequestID != "" ||
		e.DataBase64 == nil || *e.DataBase64 != base64.StdEncoding.EncodeToString(down) {
		t.Fatal("1 MiB 的真实下行没有完整抵达对应订阅")
	}
	messageSend(t, c, ipcCommand{Cmd: "ping"})
	messageNext(t, c, "pong", "")
}

func TestIPCPayloadReconfigureAndReconnect(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 767, 1)
	sub := payloadWatch(t, c, 1, "one")
	reg := ipcCommand{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "reg", Channel: sub.Channel}
	in := []byte("\x19\x0ademo:reply\xfe\x00")
	quiet := func() {
		t.Helper()
		lifecycleWrite(t, p, in)
		messageFence(t, p, 767)
		messageSend(t, c, ipcCommand{Cmd: "ping"})
		messageNext(t, c, "pong", "")
	}
	register := func() {
		t.Helper()
		payloadAction(t, c, reg, "")
		if !bytes.Equal(configFrame(t, p.r), []byte("\x12\x12minecraft:registerdemo:reply\x00")) {
			t.Fatal("新一轮未独立发送注册包")
		}
	}
	quiet()
	register()
	payloadWatch(t, c, 1, "two")
	payloadWatch(t, c, 1, "two")
	conflict := sub
	conflict.Channel = "demo:other"
	messageSend(t, c, conflict)
	if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "subscription_conflict" {
		t.Fatal("相同标识悄悄更改了订阅频道")
	}
	lifecycleWrite(t, p, in)
	seen := map[string]bool{}
	for range 2 {
		ev := messageNext(t, c, "payload", "a")
		if ev.DataBase64 == nil || *ev.DataBase64 != "/gA=" {
			t.Fatal("同频道订阅数据不一致")
		}
		seen[ev.SubscriptionID] = true
	}
	if !seen["one"] || !seen["two"] {
		t.Fatal("重复订阅造成订阅标识错配")
	}
	cancel := ipcCommand{Cmd: "unsubscribe", ID: "a", RequestID: "off", SubscriptionID: "two"}
	messageSend(t, c, cancel)
	if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "ipc_invalid_field" {
		t.Fatal("未指定代次也能取消插件消息订阅")
	}
	cancel.Generation = 1
	messageSend(t, c, cancel)
	if e := messageNext(t, c, "unsubscribed", "a"); e.Channel != sub.Channel || e.SubscriptionID != "two" {
		t.Fatal("取消回执未返回原频道或取消了错误的监听者")
	}

	// 配置阶段不接收主动发送，恢复 play 后声明清空，本地订阅保留。
	lifecycleWrite(t, p, []byte{0x69})
	ack, settings := configFrame(t, p.r), configFrame(t, p.r)
	if !bytes.Equal(ack, []byte{0x0c}) || len(settings) < 2 || settings[0] != 0 {
		t.Fatal("未正常确认重配置")
	}
	reg.RequestID = "during"
	payloadAction(t, c, reg, "ACTION_NOT_READY")
	lifecycleWrite(t, p, []byte{3})
	if !bytes.Equal(configFrame(t, p.r), []byte{3}) {
		t.Fatal("配置中混入了游戏消息")
	}
	quiet()
	reg.RequestID = "again"
	register()
	lifecycleWrite(t, p, in)
	if e := messageNext(t, c, "payload", "a"); e.SubscriptionID != "one" {
		t.Fatal("重配置后未按保留的本地订阅派发")
	}
	_ = p.Close()
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	p = messageConnect(t, c, ln, "a", 767, 2)
	for _, stale := range []ipcCommand{sub, cancel, reg,
		{Cmd: "unregister_channel", ID: "a", RequestID: "old", Generation: 1, Channel: sub.Channel},
		{Cmd: "send_payload", ID: "a", RequestID: "send", Generation: 1, Channel: sub.Channel, DataBase64: new(string)}} {
		messageSend(t, c, stale)
		if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "ipc_generation_mismatch" || e.Generation != 2 {
			t.Fatal("旧代次请求未隔离")
		}
	}
	reg.Generation = 2
	register()
	quiet()
	payloadWatch(t, c, 2, "one")
	lifecycleWrite(t, p, in)
	if e := messageNext(t, c, "payload", "a"); e.SubscriptionID != "one" || e.Generation != 2 {
		t.Fatal("同名连接的新订阅未独立生效")
	}
}

func TestIPCPayloadBudgetAndCancellation(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	q := p.ipc
	x := &ipcBot{process: p, b: &bot.Bot{}, generation: 1}
	sub := ipcCommand{Cmd: "subscribe", ID: "a", Generation: 1, RequestID: "on", SubscriptionID: "s", Category: "payload", Channel: "demo:reply"}
	p.subscription(sub, x)
	readQueued(t, q, "subscribed")
	s := x.observers.byID["s"]
	value := base64.StdEncoding.EncodeToString(make([]byte, 1<<20))
	ev := ipcEvent{Event: "payload", DataBase64: &value}
	q.offerStream(s, 0, ev)
	q.offerStream(s, 0, ev)
	x.invalidatePayloads("demo:reply")
	q.offerStream(s, 0, ev)
	p.emit(ipcEvent{Event: "pong"})
	readQueued(t, q, "payload")
	readQueued(t, q, "pong")
	if s.dropped != 1 || q.stats.DroppedMessages != 0 || q.stats.DroppedPayloads != 1 {
		t.Fatal("慢消费者挤占了控制帧或注销后在途的旧事件仍被计数")
	}
	// 让旧订阅在编码时与取消竞争。取消回执之后，即使复用同一标识也不能出现旧样本。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 8 {
			q.offerStream(s, 1, ev)
		}
	}()
	p.subscription(ipcCommand{Cmd: "unsubscribe", ID: "a", Generation: 1, RequestID: "off", SubscriptionID: "s"}, x)
	p.subscription(sub, x)
	<-done
	q.offerStream(s, 1, ev)
	line := q.next().line
	var got ipcEvent
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatal(err)
	}
	if got.Event == "payload" {
		got = readQueued(t, q, "unsubscribed")
	}
	if got.Event != "unsubscribed" || got.Dropped < 1 {
		t.Fatal("取消时未返回原订阅累计丢弃计数")
	}
	readQueued(t, q, "subscribed")
	if len(q.control) != 0 || q.subscriptions != 1 || x.observers.byID["s"].dropped != 0 {
		t.Fatal("旧消息跨过取消回执，或重订阅继承了积压状态")
	}
	x.detachObservers()
	if q.subscriptions != 0 || x.observers.active.Load() {
		t.Fatal("连接结束后仍持有订阅")
	}
}

// 已有一帧最大负载排队时，后续同样大小的样本不应再分配整帧 JSON。
func BenchmarkIPCPayloadCongestion(b *testing.B) {
	p := newTestIPCOutput(b, io.Discard)
	s := &ipcSubscription{owner: &ipcObservers{}, botID: "a", generation: 1, id: "s", category: "payload", channel: "demo:reply"}
	q := p.ipc
	q.mu.Lock()
	q.attachLocked(s)
	q.mu.Unlock()
	value := base64.StdEncoding.EncodeToString(make([]byte, 1<<20))
	ev := ipcEvent{Event: "payload", DataBase64: &value}
	q.offerStream(s, 0, ev)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		q.offerStream(s, 0, ev)
	}
	if s.dropped != uint64(b.N) || len(q.control) != 1 {
		b.Fatal("拥塞计数与实际排队数不符")
	}
}
