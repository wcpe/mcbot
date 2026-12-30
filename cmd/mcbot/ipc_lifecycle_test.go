package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

// 生命周期不能按目标事件过滤，额外通知、抢跑与重复终态都应使回放当场失败。
func lifecycleNext(t *testing.T, c *ipcclient.Client, name, id string, gen, seq, round uint64) ipcEvent {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		if !ok || ev.Event != name || ev.ID != id || ev.Generation != gen || ev.Sequence != seq || ev.SpawnRound != round ||
			ev.Terminal != (seq != 0 && (name == "disconnected" || name == "connect_failed")) {
			t.Fatalf("等待 %s/%s 代次 %d 序号 %d 轮次 %d，收到 %+v", id, name, gen, seq, round, ev)
		}
		return ev
	case <-time.After(8 * time.Second):
		t.Fatalf("等待 %s/%s 超时", id, name)
		return ipcEvent{}
	}
}

func lifecycleClient(t *testing.T) (*ipcclient.Client, *net.TCPListener) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	c, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	lifecycleNext(t, c, "ready", "", 0, 0, 0)
	if err := c.Negotiate("hello", ipcclient.ProtocolVersion); err != nil {
		t.Fatal(err)
	}
	lifecycleNext(t, c, "negotiated", "", 0, 0, 0)
	return c, ln
}

func lifecycleQuit(t *testing.T, c *ipcclient.Client) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	lifecycleNext(t, c, "exiting", "", 0, 0, 0)
	if _, ok := <-c.Events(); ok {
		t.Fatal("退出后收到额外事件")
	}
}

func TestIPCLifecycleOptIn(t *testing.T) {
	events := runIPCTranscript(t, strings.Join([]string{
		`{"cmd":"spawn","id":"a","lifecycle_events":true}`,
		`{"cmd":"negotiate","ipc_versions":[1]}`,
		`{"cmd":"ping","lifecycle_events":true}`,
		`{"cmd":"spawn","request_id":"invalid","id":"a","lifecycle_events":true}`,
		`{"cmd":"ping"}`, `{"cmd":"quit"}`, "",
	}, "\n"))
	if eventNames(events) != "ready,protocol_error,negotiated,protocol_error,connect_failed,pong,exiting" ||
		events[1].ErrorCode != "ipc_negotiation_required" || events[3].ErrorCode != "ipc_invalid_field" {
		t.Fatalf("空进程误发事件或观察开关未限制在协商后的 spawn：%+v", events)
	}
	if e := events[4]; e.RequestID != "invalid" || e.ErrorCode != "INVALID_CONFIG" || !e.Terminal || e.Sequence != 0 || e.Generation != 0 {
		t.Fatalf("预检失败不应占用连接代次 %+v", e)
	}
}

func TestIPCLifecycleGenerationBudget(t *testing.T) {
	s := newIPCSession()
	if s.connectionGeneration(strings.Repeat("a", ipcMaxSubscriptionIDBytes+1), 2, true) != 2 || len(s.generations) != 0 {
		t.Fatal("超长标识不应进入代次表")
	}
	for i := 1; i <= ipcMaxGenerationIDs; i++ {
		if s.connectionGeneration(strconv.Itoa(i), uint64(i), true) != 1 {
			t.Fatal("首次连接受其他 Bot 代次干扰")
		}
	}
	for i, id := range []string{"other", "another", "other"} {
		serial := uint64(ipcMaxGenerationIDs + 1 + i)
		if s.connectionGeneration(id, serial, true) != serial {
			t.Fatal("预算外的连接复用了代次")
		}
	}
	if len(s.generations) != ipcMaxGenerationIDs || s.connectionGeneration("1", ipcMaxGenerationIDs+4, true) != 2 {
		t.Fatal("代次表超出上限或已记录的身份被淘汰")
	}
}

func TestIPCLifecycleLoginHookPanic(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	b := &bot.Bot{Username: "Probe", Protocol: 763, OnLogin: func() { panic("private-fixture") }}
	done := make(chan error, 1)
	go func() { done <- b.ConnectContext(t.Context(), ln.Addr().String()) }()
	conn, r := acceptConfigClient(t, ln, "Probe")
	loginConfigClient(t, conn)
	if configFrame(t, r) != nil {
		t.Fatal("回调异常后连接未关闭")
	}
	select {
	case err := <-done:
		if err == nil || strings.Contains(err.Error(), "private-fixture") || b.ActionReadiness().Play {
			t.Fatal("登录回调异常未隔离")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("登录回调异常后未返回")
	}
}

func lifecycleDial(t *testing.T, c *ipcclient.Client, ln *net.TCPListener, id string, protocol int32, observe bool) *batchPeer {
	t.Helper()
	if err := c.SendCommand(ipcCommand{Cmd: "spawn", ID: id, Username: "Probe" + id, RequestID: "join-" + id, GameProtocol: protocol, Addr: ln.Addr().String(), LifecycleEvents: observe}); err != nil {
		t.Fatal(err)
	}
	if err := ln.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := &batchPeer{Conn: conn, r: bufio.NewReader(conn), name: "Probe" + id}
	hello, login := configFrame(t, peer.r), configFrame(t, peer.r)
	if !bytes.HasPrefix(hello, binary.AppendUvarint([]byte{0}, uint64(protocol))) ||
		!bytes.HasPrefix(login, append([]byte{0, byte(len(peer.name))}, peer.name...)) {
		t.Fatal("对端收到的协议号或登录身份不符")
	}
	return peer
}

func lifecycleWrite(t *testing.T, p *batchPeer, body []byte) {
	t.Helper()
	if _, err := p.Write(append(binary.AppendUvarint(nil, uint64(len(body))), body...)); err != nil {
		t.Fatal(err)
	}
}

func TestIPCLifecycleLoginBoundary(t *testing.T) {
	c, ln := lifecycleClient(t)
	refused := lifecycleDial(t, c, ln, "a", 767, true)
	reason := `{"text":"fixture refused"}`
	lifecycleWrite(t, refused, append([]byte{0, byte(len(reason))}, reason...))
	failed := lifecycleNext(t, c, "connect_failed", "a", 1, 1, 0)
	if failed.RequestID != "join-a" || failed.ErrorCode != "CONNECT_FAILED" || strings.Contains(failed.Error, "fixture") {
		t.Fatal("拒绝登录时错误归因或脱敏不符")
	}
	if configFrame(t, refused.r) != nil {
		t.Fatal("登录拒绝后仍发送数据")
	}

	// 767 的 login acknowledged 和 finish_configuration 均为 0x03。分开收发，
	// 不给进程发配置完成帧，直到从独立管道收到 login，排除用 connected 倒推出登录的情况。
	for _, gen := range []uint64{2, 3} {
		p := lifecycleDial(t, c, ln, "a", 767, true)
		login := append([]byte{2}, make([]byte, 16)...)
		login = append(login, byte(len(p.name)))
		login = append(login, p.name...)
		lifecycleWrite(t, p, append(login, 0, 0))
		if !bytes.Equal(configFrame(t, p.r), []byte{3}) {
			t.Fatal("缺少登录确认")
		}
		if info := configFrame(t, p.r); len(info) < 2 || info[0] != 0 {
			t.Fatal("缺少配置阶段客户端设置")
		}
		ev := lifecycleNext(t, c, "login", "a", gen, 1, 0)
		if ev.GameProtocol != 767 || ev.RequestID != "join-a" {
			t.Fatal("登录缺少协议号或请求关联")
		}
		if gen == 2 {
			p.Close()
			if end := lifecycleNext(t, c, "connect_failed", "a", gen, 2, 0); end.ErrorCode != "CONNECT_FAILED" || end.RequestID != ev.RequestID {
				t.Fatal("配置中断归因错误")
			}
			continue
		}
		lifecycleWrite(t, p, []byte{3})
		if !bytes.Equal(configFrame(t, p.r), []byte{3}) {
			t.Fatal("缺少配置完成确认")
		}
		lifecycleNext(t, c, "connected", "a", gen, 2, 0)
		p.Close()
		if end := lifecycleNext(t, c, "disconnected", "a", gen, 3, 0); end.ErrorCode != "CONNECT_ENDED" {
			t.Fatal("进入世界前断线归因错误")
		}
	}
	lifecycleQuit(t, c)
}

func lifecyclePosition(t *testing.T, p *batchPeer, teleport byte) {
	t.Helper()
	body := make([]byte, 35)
	body[0], body[34] = 0x3c, teleport
	binary.BigEndian.PutUint64(body[1:], math.Float64bits(float64(teleport)))
	binary.BigEndian.PutUint64(body[9:], math.Float64bits(65))
	lifecycleWrite(t, p, body)
	// 过滤常规移动帧，以服务端读到本轮传送确认作为处理进度依据。
	for {
		frame := configFrame(t, p.r)
		if len(frame) == 0 {
			t.Fatal("确认前断线")
		}
		if frame[0] == 0 {
			if !bytes.Equal(frame, []byte{0, teleport}) {
				t.Fatal("传送确认编号错误")
			}
			return
		}
	}
}

func lifecycleRespawn(t *testing.T, p *batchPeer) {
	t.Helper()
	body := []byte{0x41}
	for range 2 {
		body = append(body, "\x13minecraft:overworld"...)
	}
	body = append(body, make([]byte, 8)...)
	lifecycleWrite(t, p, append(body, 0, 0xff, 0, 0, 1, 0, 0))
}

func TestIPCLifecycleSpawnRounds(t *testing.T) {
	c, ln := lifecycleClient(t)
	start := func(id string) *batchPeer {
		p := lifecycleDial(t, c, ln, id, 763, true)
		loginConfigClient(t, p.Conn)
		lifecycleNext(t, c, "login", id, 1, 1, 0)
		lifecycleNext(t, c, "connected", id, 1, 2, 0)
		return p
	}
	a, b := start("a"), start("b")
	lifecyclePosition(t, b, 11)
	lifecycleNext(t, c, "spawned", "b", 1, 3, 1)
	lifecyclePosition(t, a, 12)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	lifecyclePosition(t, a, 13)
	lifecycleRespawn(t, a)
	lifecyclePosition(t, a, 14)
	lifecycleNext(t, c, "respawned", "a", 1, 4, 2)
	lifecyclePosition(t, a, 15)
	a.Close()
	lifecycleNext(t, c, "disconnected", "a", 1, 5, 0)
	for range 2 {
		if err := c.SendCommand(ipcCommand{Cmd: "disconnect", ID: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	lifecycleNext(t, c, "disconnected", "b", 1, 4, 0)

	// 同一个进程切回旧模式，即使有普通传送和重生也必须严格保留原来的事件数和字段。
	old := lifecycleDial(t, c, ln, "a", 763, false)
	loginConfigClient(t, old.Conn)
	lifecycleNext(t, c, "connected", "a", 3, 0, 0)
	lifecyclePosition(t, old, 16)
	lifecycleRespawn(t, old)
	lifecyclePosition(t, old, 17)
	old.Close()
	lifecycleNext(t, c, "disconnected", "a", 3, 0, 0)
	rejoin := lifecycleDial(t, c, ln, "a", 763, true)
	loginConfigClient(t, rejoin.Conn)
	lifecycleNext(t, c, "login", "a", 4, 1, 0)
	lifecycleNext(t, c, "connected", "a", 4, 2, 0)
	lifecyclePosition(t, rejoin, 18)
	lifecycleNext(t, c, "spawned", "a", 4, 3, 1)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	lifecycleNext(t, c, "disconnected", "a", 4, 4, 0)
	lifecycleQuit(t, c)
}

func TestIPCLifecycleBlockedOutput(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	s := newIPCSession()
	s.negotiatedVersion = 1
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	created := make(chan *ipcBot, 1)
	go func() {
		created <- p.spawn(s, ipcCommand{Cmd: "spawn", ID: "b", Username: "Probe", Addr: ln.Addr().String(), GameProtocol: 763, LifecycleEvents: true}, false, 1)
	}()
	conn, r := acceptConfigClient(t, ln, "Probe")
	loginConfigClient(t, conn)
	var x *ipcBot
	select {
	case x = <-created:
		if x == nil {
			t.Fatal("连接失败")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("连接未交付")
	}
	defer x.close()
	peer := &batchPeer{Conn: conn, r: r}
	readQueued(t, p.ipc, "login")
	readQueued(t, p.ipc, "connected")
	// 输出线程被挡住时，服务端仍须收到所有确认。恢复后不允许合并或丢弃出生轮次。
	const rounds = 40
	func() {
		p.outMu.Lock()
		defer p.outMu.Unlock()
		for i := 1; i <= rounds; i++ {
			if i > 1 {
				lifecycleRespawn(t, peer)
			}
			lifecyclePosition(t, peer, byte(i))
		}
	}()
	x.close()
	for i := uint64(1); i <= rounds; i++ {
		name := "respawned"
		if i == 1 {
			name = "spawned"
		}
		if e := readQueued(t, p.ipc, name); e.SpawnRound != i || e.Sequence != i+2 {
			t.Fatalf("轮次错序 %+v", e)
		}
	}
	if e := readQueued(t, p.ipc, "disconnected"); !e.Terminal || e.Sequence != rounds+3 || p.ipc.next().line != nil {
		t.Fatal("未按序收尾")
	}
}
