package main

import (
	"encoding/binary"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
)

func nextLifecycleEvent(t *testing.T, c *ipcclient.Client) ipcclient.Event {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		if !ok {
			t.Fatal("IPC 事件流提前关闭")
		}
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("等待 IPC 生命周期事件超时")
		return ipcclient.Event{}
	}
}

func waitLifecycleEvent(t *testing.T, c *ipcclient.Client, name, id string) ipcclient.Event {
	t.Helper()
	for {
		ev := nextLifecycleEvent(t, c)
		if ev.Event == name && (id == "" || ev.ID == id) {
			return ev
		}
	}
}

func TestIPCLifecycleReadyAndIndependentGeneration(t *testing.T) {
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	c, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if ev := waitLifecycleEvent(t, c, "ready", ""); ev.Generation != 0 || ev.SpawnRound != 0 {
		t.Fatalf("进程 ready 不应携带 Bot 生命周期字段 %+v", ev)
	}
	if err := c.Negotiate("lifecycle", ipcclient.ProtocolVersion); err != nil {
		t.Fatal(err)
	}
	waitLifecycleEvent(t, c, "negotiated", "")

	for _, id := range []string{"first", "second"} {
		if err := c.SendCommand(ipcclient.Command{
			Cmd: "spawn", ID: id, RequestID: "spawn-" + id, Addr: server.BoundAddr().String(),
			Username: "life" + id, GameProtocol: 763,
		}); err != nil {
			t.Fatal(err)
		}
		connected := waitLifecycleEvent(t, c, "connected", id)
		login := waitLifecycleEvent(t, c, "login", id)
		if connected.Generation != 1 || login.Generation != 1 || connected.Sequence != 1 || login.Sequence != 2 {
			t.Fatalf("Bot %s 的连接代次或序号不独立 %+v %+v", id, connected, login)
		}
	}

	for _, id := range []string{"first", "second"} {
		if err := c.SendCommand(ipcclient.Command{Cmd: "disconnect", ID: id}); err != nil {
			t.Fatal(err)
		}
		ev := waitLifecycleEvent(t, c, "disconnected", id)
		if !ev.Terminal || ev.Generation != 1 || ev.Sequence != 3 {
			t.Fatalf("Bot %s 的断线终态重复或序号错误 %+v", id, ev)
		}
	}
}

func appendLifecycleVarint(dst []byte, value int) []byte {
	for {
		b := byte(value & 0x7f)
		value >>= 7
		if value != 0 {
			b |= 0x80
		}
		dst = append(dst, b)
		if value == 0 {
			return dst
		}
	}
}

func lifecycleFrame(body []byte) []byte {
	frame := appendLifecycleVarint(nil, len(body))
	return append(frame, body...)
}

func lifecyclePosition(teleportID int) []byte {
	body := []byte{0x3c}
	var f64 [8]byte
	var f32 [4]byte
	for _, value := range []float64{float64(teleportID), 65, -3} {
		binary.BigEndian.PutUint64(f64[:], math.Float64bits(value))
		body = append(body, f64[:]...)
	}
	for _, value := range []float32{0, 0} {
		binary.BigEndian.PutUint32(f32[:], math.Float32bits(value))
		body = append(body, f32[:]...)
	}
	body = append(body, 0)
	return append(body, appendLifecycleVarint(nil, teleportID)...)
}

func lifecycleRespawn() []byte {
	body := []byte{0x41}
	appendString := func(value string) {
		body = append(body, appendLifecycleVarint(nil, len(value))...)
		body = append(body, value...)
	}
	appendString("minecraft:overworld")
	appendString("minecraft:overworld")
	body = append(body, make([]byte, 8)...)
	body = append(body, 0, 0xff, 0, 0, 1, 0)
	body = append(body, appendLifecycleVarint(nil, 0)...)
	return body
}

func TestIPCLifecycleSpawnRoundsAndNoFalseSpawn(t *testing.T) {
	var mu sync.Mutex
	firstFrame := true
	respawnSent := false
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	server.OnServerboundFrame = func(conn net.Conn, frame []byte) {
		mu.Lock()
		defer mu.Unlock()
		if firstFrame {
			firstFrame = false
			_, _ = conn.Write(lifecycleFrame(lifecyclePosition(1)))
			return
		}
		if !respawnSent && len(frame) >= 2 && frame[0] == 0 {
			respawnSent = true
			_, _ = conn.Write(lifecycleFrame(lifecycleRespawn()))
			_, _ = conn.Write(lifecycleFrame(lifecyclePosition(2)))
		}
	}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	c, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if ev := waitLifecycleEvent(t, c, "ready", ""); ev.ID != "" {
		t.Fatal("没有 Bot 时 ready 不应带 Bot 标识")
	}
	if err := c.Negotiate("rounds", ipcclient.ProtocolVersion); err != nil {
		t.Fatal(err)
	}
	waitLifecycleEvent(t, c, "negotiated", "")
	if err := c.SendCommand(ipcclient.Command{Cmd: "spawn", ID: "rounds", Addr: server.BoundAddr().String(), Username: "rounds", GameProtocol: 763}); err != nil {
		t.Fatal(err)
	}
	connected := waitLifecycleEvent(t, c, "connected", "rounds")
	login := waitLifecycleEvent(t, c, "login", "rounds")
	spawned := waitLifecycleEvent(t, c, "spawned", "rounds")
	if connected.Sequence != 1 || login.Sequence != 2 || spawned.Sequence != 3 || spawned.SpawnRound != 1 || spawned.Generation != 1 {
		t.Fatalf("首次出生事件字段错误 %+v %+v %+v", connected, login, spawned)
	}
	respawned := waitLifecycleEvent(t, c, "respawned", "rounds")
	if respawned.Sequence != 4 || respawned.SpawnRound != 2 || respawned.Generation != 1 {
		t.Fatalf("重生轮次事件字段错误 %+v", respawned)
	}
	if err := c.SendCommand(ipcclient.Command{Cmd: "disconnect", ID: "rounds"}); err != nil {
		t.Fatal(err)
	}
	terminal := waitLifecycleEvent(t, c, "disconnected", "rounds")
	if !terminal.Terminal || terminal.Sequence != 5 || terminal.SpawnRound != 0 {
		t.Fatalf("断线终态字段错误 %+v", terminal)
	}
}

func TestIPCLifecycleLoginFailureHasNoSpawn(t *testing.T) {
	events := runIPCTranscript(t, strings.Join([]string{
		`{"cmd":"negotiate","request_id":"failure","ipc_versions":[1]}`,
		`{"cmd":"spawn","id":"failed","addr":"127.0.0.1:1","username":"failed","game_protocol":763}`,
		`{"cmd":"quit"}`,
		"",
	}, "\n"))
	if got := eventNames(events); got != "ready,negotiated,connect_failed,exiting" {
		t.Fatalf("登录失败不应产生生命周期成功事件: %s %+v", got, events)
	}
	for _, ev := range events {
		if ev.Event == "login" || ev.Event == "spawned" || ev.Event == "respawned" {
			t.Fatalf("登录失败产生了错误事件 %+v", ev)
		}
	}
}
