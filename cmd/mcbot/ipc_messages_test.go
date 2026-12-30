package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/session"
)

func messageSend(t *testing.T, c *ipcclient.Client, cmd ipcCommand) {
	t.Helper()
	if err := c.SendCommand(cmd); err != nil {
		t.Fatal(err)
	}
}

func messageNext(t *testing.T, c *ipcclient.Client, name, id string) ipcEvent {
	t.Helper()
	select {
	case e, ok := <-c.Events():
		if !ok || e.Event != name || e.ID != id {
			t.Fatalf("期望 %s/%s，实际 %s/%s %s", id, name, e.ID, e.Event, e.ErrorCode)
		}
		return e
	case <-time.After(8 * time.Second):
		t.Fatalf("等待 %s/%s 超时", id, name)
		return ipcEvent{}
	}
}

func messageConnect(t *testing.T, c *ipcclient.Client, ln *net.TCPListener, id string, proto int32, gen uint64) *batchPeer {
	t.Helper()
	p := lifecycleDial(t, c, ln, id, proto, true)
	login := append([]byte{2}, make([]byte, 16)...)
	login = append(login, byte(len(p.name)))
	login = append(login, p.name...)
	login = append(login, 0)
	if proto == 767 {
		login = append(login, 0)
	}
	lifecycleWrite(t, p, login)
	lifecycleNext(t, c, "login", id, gen, 1, 0)
	if proto == 767 {
		if !bytes.Equal(configFrame(t, p.r), []byte{3}) {
			t.Fatal("协议 767 缺少登录确认")
		}
		if f := configFrame(t, p.r); len(f) < 2 || f[0] != 0 {
			t.Fatal("缺少客户端设置")
		}
		lifecycleWrite(t, p, []byte{3})
		if !bytes.Equal(configFrame(t, p.r), []byte{3}) {
			t.Fatal("缺少配置结束确认")
		}
	}
	lifecycleNext(t, c, "connected", id, gen, 2, 0)
	return p
}

// 心跳应答只在处理过同一连接的前序包后出现，不用短暂静默代替未交付断言。
func messageFence(t *testing.T, p *batchPeer, proto int32) {
	t.Helper()
	from, to := byte(0x23), byte(0x12)
	if proto == 767 {
		from, to = 0x26, 0x18
	}
	key := []byte{8, 7, 6, 5, 4, 3, 2, 1}
	lifecycleWrite(t, p, append([]byte{from}, key...))
	for {
		f := configFrame(t, p.r)
		if len(f) == 0 {
			t.Fatal("等待心跳时对端已关闭")
		}
		if f[0] == to {
			if !bytes.Equal(f[1:], key) {
				t.Fatal("心跳内容错误")
			}
			return
		}
	}
}

func systemSample(proto int32, text string, overlay bool) []byte {
	id := byte(0x64)
	var content []byte
	if proto == 767 {
		id = 0x6c
		content = append(binary.BigEndian.AppendUint16([]byte{8}, uint16(len(text))), text...)
	} else {
		raw := []byte(strconv.Quote(text))
		content = append(binary.AppendUvarint(nil, uint64(len(raw))), raw...)
	}
	packet := append([]byte{id}, content...)
	if overlay {
		return append(packet, 1)
	}
	return append(packet, 0)
}

func playerSample(proto int32) []byte {
	// 玩家消息没有签名、历史和无签名组件，正文与本地发送的文字刻意不同。
	id := byte(0x35)
	if proto == 767 {
		id = 0x39
	}
	f := append([]byte{id}, make([]byte, 16)...)
	f = append(f, 1, 0, 6)
	f = append(f, "玩家"...)
	f = append(f, make([]byte, 16)...)
	f = append(f, 0, 0, 0)
	if proto == 767 {
		return append(f, 1, 8, 0, 1, 'A', 0)
	}
	return append(f, 0, 3, '"', 'A', '"', 0)
}

func TestIPCMessageWire(t *testing.T) {
	for _, proto := range []int32{763, 767} {
		t.Run(strconv.Itoa(int(proto)), func(t *testing.T) {
			c, ln := lifecycleClient(t)
			a, b := messageConnect(t, c, ln, "a", proto, 1), messageConnect(t, c, ln, "b", proto, 1)
			lifecycleWrite(t, a, systemSample(proto, "订阅前", false))
			messageFence(t, a, proto)
			sub := func(id, sid string, component bool) {
				messageSend(t, c, ipcCommand{Cmd: "subscribe", ID: id, Generation: 1, RequestID: "watch-" + sid, Category: "message", SubscriptionID: sid, IncludeComponent: component})
				if e := messageNext(t, c, "subscribed", id); e.Category != "message" || e.SubscriptionID != sid || e.Generation != 1 {
					t.Fatal("订阅归属错误")
				}
			}
			sub("a", "text", false)
			sub("a", "detail", true)
			sub("b", "text", false)
			messageSend(t, c, ipcCommand{Cmd: "chat", ID: "a", Message: "out"})
			up := byte(5)
			if proto == 767 {
				up = 6
			}
			if !bytes.HasPrefix(configFrame(t, a.r), []byte{up, 3, 'o', 'u', 't'}) {
				t.Fatal("对端未收到实际聊天包")
			}
			messageFence(t, a, proto)
			messageSend(t, c, ipcCommand{Cmd: "ping", RequestID: "quiet"})
			messageNext(t, c, "pong", "")

			// 坏帧隔离后按接收顺序交付，两个订阅看到同一游标，但只有显式订阅含组件。
			lifecycleWrite(t, a, []byte{systemSample(proto, "", false)[0], 0xff})
			lifecycleWrite(t, a, playerSample(proto))
			lifecycleWrite(t, a, systemSample(proto, "\u00a7a系统\u00a7r", false))
			lifecycleWrite(t, a, systemSample(proto, "栏", true))
			lifecycleWrite(t, a, systemSample(proto, "", false))
			for i, want := range []struct{ kind, text, packet string }{{"chat", "玩家", "player_chat"}, {"system", "系统", "system_chat"}, {"action_bar", "栏", "system_chat"}, {"system", "", "system_chat"}} {
				hits := map[string]bool{}
				for range 2 {
					e := messageNext(t, c, "message", "a")
					m := e.Message
					if e.Generation != 1 || e.Category != "message" || e.Dropped != 0 || e.Sequence != 0 || hits[e.SubscriptionID] || m == nil || m.Cursor != uint64(i+2) || m.Kind != want.kind || m.Text != want.text || m.Packet != want.packet || m.SpawnRound != 1 || m.ReceivedAtMS <= 0 {
						t.Fatalf("消息类别、次序或连接错误，序号 %d", i)
					}
					hits[e.SubscriptionID] = true
					if e.SubscriptionID == "detail" {
						if !json.Valid(m.Component) || m.ComponentOmitted {
							t.Fatal("缺少原始组件")
						}
					} else if e.SubscriptionID != "text" || m.Component != nil {
						t.Fatal("原始组件投递到其他订阅")
					}
				}
			}
			for _, sid := range []string{"text", "detail"} {
				messageSend(t, c, ipcCommand{Cmd: "unsubscribe", ID: "a", Generation: 1, RequestID: "stop-" + sid, SubscriptionID: sid})
				messageNext(t, c, "unsubscribed", "a")
			}
			lifecycleWrite(t, a, systemSample(proto, "已取消", false))
			messageFence(t, a, proto)
			lifecycleWrite(t, b, systemSample(proto, "仅乙", false))
			if e := messageNext(t, c, "message", "b"); e.Message == nil || e.Message.Cursor != 1 || e.Message.Text != "仅乙" || e.Message.Component != nil {
				t.Fatal("消息跨 Bot 或订阅泄露")
			}
			for _, id := range []string{"a", "b"} {
				messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: id})
				lifecycleNext(t, c, "disconnected", id, 1, 3, 0)
			}
			lifecycleQuit(t, c)
		})
	}
}

func TestIPCMessageSubscriptionBudget(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	x := &ipcBot{process: p, b: &bot.Bot{}, generation: 3}
	sub := ipcCommand{Cmd: "subscribe", ID: "a", RequestID: "s", SubscriptionID: "s", Category: "message", IncludeComponent: true}
	p.subscription(sub, x)
	readQueued(t, p.ipc, "subscribed")
	if !x.observers.rawMessages.Load() {
		t.Fatal("组件观察未启用")
	}
	sub.IncludeComponent = false
	p.subscription(sub, x)
	if e := readQueued(t, p.ipc, "protocol_error"); e.ErrorCode != "subscription_conflict" {
		t.Fatal("相同订阅标识不能自动改变原文权限")
	}
	msg := bot.ReceivedMessage{Message: session.Message{Kind: session.MessageSystem, Text: "x", Component: json.RawMessage(`"x"`)}}
	for i := 1; i <= ipcControlFrames; i++ {
		msg.Cursor = uint64(i)
		x.receivedMessage(msg)
	}
	p.emit(ipcEvent{Event: "pong"})
	for i := 1; i <= ipcControlFrames/2; i++ {
		e := readQueued(t, p.ipc, "message")
		if e.Message == nil || e.Message.Cursor != uint64(i) {
			t.Fatal("消息不应被合并")
		}
	}
	readQueued(t, p.ipc, "pong")
	msg.Component = json.RawMessage(strings.Repeat("x", ipcMessageComponentBytes+1))
	x.receivedMessage(msg)
	e := readQueued(t, p.ipc, "message")
	if e.Message == nil || !e.Message.ComponentOmitted || e.Message.Component != nil || e.Dropped != ipcControlFrames/2 || p.ipc.snapshot().DroppedMessages != e.Dropped {
		t.Fatal("积压统计或超大组件处理错误")
	}
	x.detachObservers()
	if x.observers.rawMessages.Load() || p.ipc.subscriptions != 0 {
		t.Fatal("断线残留组件订阅")
	}
}
