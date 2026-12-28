package main

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
)

func TestIPCActionFailureIsolation(t *testing.T) {
	observed := make(chan struct{}, 1)
	server := &testkit.MockServer{
		Addr: "127.0.0.1:0",
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			if bytes.Equal(frame, []byte{0x28, 0, 5}) {
				select {
				case observed <- struct{}{}:
				default:
				}
			}
		},
	}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	session := newIPCSession()
	session.negotiate(ipcCommand{IPCVersions: []int{1}})
	connect := func(id string) *ipcBot {
		t.Helper()
		b := newIPCBot(ipcCommand{Username: id, Protocol: 763}, session.registry)
		if err := b.Connect(server.BoundAddr().String()); err != nil {
			t.Fatal(err)
		}
		go func() { _ = b.Run() }()
		t.Cleanup(func() {
			b.Close()
			<-b.Done()
		})
		return &ipcBot{b: b}
	}
	first, second := connect("probeA"), connect("probeB")
	actions, err := session.protocolActions(763)
	if err != nil {
		t.Fatal(err)
	}
	// 只替换当前会话中的动作，保持全局注册表和另一个机器人的连接不变。
	const marker = "private-input-example"
	actions["swing"] = ipcActionSpec{run: func(ipcCall) error { panic(marker) }}
	err = session.runAction(ipcCommand{Cmd: "swing", ID: "a"}, first, nil)
	if structuredErrorCode(err) != bot.ActionErrorExecutionFailed || strings.Contains(err.Error(), marker) {
		t.Fatalf("动作异常未正确隔离 %v", err)
	}
	ev := session.capabilities(ipcCommand{ID: "b", RequiredActions: []string{bot.ActionSwitchItem}}, second)
	if ev.Capabilities == nil || !ev.Capabilities.SessionReady {
		t.Fatalf("另一个机器人的切槽预检失败 %+v", ev)
	}
	if err := session.runAction(ipcCommand{Cmd: bot.ActionSwitchItem, ID: "b", Slot: 5}, second, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-observed:
	case <-time.After(5 * time.Second):
		t.Fatal("另一个机器人的切槽包未到达服务端")
	}
}
