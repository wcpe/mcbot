package main

import (
	"bytes"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestIPCWorldCancelsWait(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 763, 1)
	lifecyclePosition(t, p, 1)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	req := waitRequest("old")
	req.SpawnRound = 0
	startMessageWait(t, c, req)
	lifecycleRespawn(t, p)
	lifecycleWrite(t, p, systemSample(763, req.Text, false))
	lifecyclePosition(t, p, 2)
	expectMessageAction(t, c, req, "cancelled", "ACTION_WORLD_CHANGED")
	lifecycleNext(t, c, "respawned", "a", 1, 4, 2)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 1, 5, 0)
	lifecycleQuit(t, c)
}

func TestIPCRestoreOnlyOptedIn(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 763, 1)
	sub := payloadWatch(t, c, 1, "temporary")
	sub.RequestID, sub.SubscriptionID, sub.Restore = "permanent", "permanent", true
	messageSend(t, c, sub)
	messageNext(t, c, "subscribed", "a")
	reg := ipcCommand{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "reg", Channel: sub.Channel, Restore: true}
	payloadAction(t, c, reg, "")
	want := []byte("\x0d\x12minecraft:registerdemo:reply\x00")
	if !bytes.Equal(configFrame(t, p.r), want) {
		t.Fatal("缺少首次声明")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", RequestID: "leave", Generation: 1, Reconnect: &ipcclient.ReconnectPolicy{MaxAttempts: 1}})
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	retryEvent(t, c, "waiting", "leave", 1, 1)
	retryEvent(t, c, "connecting", "leave", 2, 1)
	conn, r := acceptConfigClient(t, ln, "Probea")
	loginConfigClient(t, conn)
	lifecycleNext(t, c, "login", "a", 2, 1, 0)
	lifecycleNext(t, c, "connected", "a", 2, 2, 0)
	if !bytes.Equal(configFrame(t, r), want) {
		t.Fatal("重连未恢复声明")
	}
	next := &batchPeer{Conn: conn, r: r}
	lifecyclePosition(t, next, 1)
	lifecycleNext(t, c, "spawned", "a", 2, 3, 1)
	retryEvent(t, c, "completed", "leave", 2, 1)
	lifecycleWrite(t, next, []byte("\x17\x0ademo:reply\x01"))
	messageFence(t, next, 763)
	if e := messageNext(t, c, "payload", "a"); e.Generation != 2 || e.SubscriptionID != "permanent" {
		t.Fatal("恢复了未授权的订阅或沿用旧代")
	}
	messageSend(t, c, ipcCommand{Cmd: "ping"})
	messageNext(t, c, "pong", "")
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 2, 4, 0)
	lifecycleQuit(t, c)
}

func TestIPCRestoreChannel(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 767, 1)
	sub := payloadWatch(t, c, 1, "listener")
	reg := ipcCommand{Cmd: "register_channel", ID: "a", Generation: 1, RequestID: "reg", Channel: sub.Channel, Restore: true}
	payloadAction(t, c, reg, "")
	want := []byte("\x12\x12minecraft:registerdemo:reply\x00")
	if !bytes.Equal(configFrame(t, p.r), want) {
		t.Fatal("未收到初始声明")
	}
	// 重配置后再次确认位置，连续校正不能额外产生出生事件。
	position := func(id byte) {
		body := make([]byte, 35)
		body[0], body[34] = 0x40, id
		lifecycleWrite(t, p, body)
		for {
			frame := configFrame(t, p.r)
			if len(frame) == 0 || frame[0] == 0x12 {
				t.Fatal("缺少位置确认或重复声明")
			}
			if bytes.Equal(frame, []byte{0, id}) {
				return
			}
		}
	}
	position(1)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	for i := uint64(2); i <= 3; i++ {
		lifecycleWrite(t, p, []byte{0x69})
		ack := configFrame(t, p.r)
		for len(ack) > 0 && ack[0] != 0x0c {
			ack = configFrame(t, p.r)
		}
		if !bytes.Equal(ack, []byte{0x0c}) || configFrame(t, p.r)[0] != 0 {
			t.Fatal("未开始配置")
		}
		messageSend(t, c, ipcCommand{Cmd: "state", ID: "a", Generation: 1})
		if s := messageNext(t, c, "state", "a").State; s == nil || s.Ready || s.Position != nil {
			t.Fatal("配置期间仍发布旧位置")
		}
		lifecycleWrite(t, p, []byte{3})
		if !bytes.Equal(configFrame(t, p.r), []byte{3}) || !bytes.Equal(configFrame(t, p.r), want) {
			t.Fatal("新配置未独立重申声明")
		}
		position(byte(i))
		position(byte(i) + 10)
		if e := lifecycleNext(t, c, "respawned", "a", 1, 2+i, i); e.Reason != "reconfiguration" {
			t.Fatal("未标记重新配置")
		}
		lifecycleWrite(t, p, []byte("\x19\x0ademo:reply\xfe\x00"))
		if messageNext(t, c, "payload", "a").SubscriptionID != "listener" {
			t.Fatal("订阅错配")
		}
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 1, 6, 0)
	lifecycleQuit(t, c)
}
