package main

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

type batchFixture struct {
	ln     *net.TCPListener
	cancel context.CancelFunc
	done   chan *configError
	report configReport
}

type batchPeer struct {
	net.Conn
	r    *bufio.Reader
	name string
}

func startBatchFixture(t *testing.T, doc string) *batchFixture {
	t.Helper()
	return startBatchDocument(t, doc, ".json")
}

func startBatchDocument(t *testing.T, doc, ext string) *batchFixture {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	plan, problem := parseConfig([]byte(strings.Replace(doc, "127.0.0.1:25565", ln.Addr().String(), 1)), ext)
	if problem != nil {
		t.Fatal(problem)
	}
	ctx, cancel := context.WithCancel(t.Context())
	f := &batchFixture{ln: ln, cancel: cancel, done: make(chan *configError, 1)}
	t.Cleanup(cancel)
	go func() { f.done <- plan.execute(ctx, &f.report) }()
	return f
}

// 同批成员的网络到达次序不固定，身份直接由独立对端从登录包读取。
func (f *batchFixture) accept(t *testing.T) *batchPeer {
	t.Helper()
	deadline := time.Now().Add(7 * time.Second)
	if err := f.ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	c, err := f.ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	h, login := configFrame(t, r), configFrame(t, r)
	if !bytes.HasPrefix(h, []byte{0, 0xfb, 5}) || len(login) < 3 || login[0] != 0 || len(login) < 2+int(login[1]) {
		t.Fatal("无效握手或登录")
	}
	return &batchPeer{c, r, string(login[2 : 2+int(login[1])])}
}

func (p *batchPeer) spawn(t *testing.T) {
	t.Helper()
	spawnConfigClient(t, p.Conn)
	if !bytes.Equal(configFrame(t, p.r), []byte{0, 42}) {
		t.Fatal("未确认出生位置")
	}
	if packet := configFrame(t, p.r); len(packet) != 34 || packet[0] != 0x15 {
		t.Fatal("未同步出生位置")
	}
}

func (p *batchPeer) expectWaiting(t *testing.T) {
	t.Helper()
	if err := p.SetReadDeadline(time.Now().Add(120 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	_, err := p.r.Peek(1)
	if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
		t.Fatalf("屏障提前发送动作或连接未等待 %v", err)
	}
	if err := p.SetReadDeadline(time.Now().Add(7 * time.Second)); err != nil {
		t.Fatal(err)
	}
}

func (p *batchPeer) expectSlots(t *testing.T, want ...byte) {
	t.Helper()
	if got := observedSlots(t, p.r); !bytes.Equal(got, want) {
		t.Fatalf("对端收到 %v，预期 %v", got, want)
	}
}

func (f *batchFixture) expectDone(t *testing.T, code string) {
	t.Helper()
	select {
	case e := <-f.done:
		if e == nil && code != "" || e != nil && e.Code != code {
			t.Fatalf("期望 %q，实际 %v", code, e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("批次未及时收尾")
	}
	if err := f.ln.SetDeadline(time.Now().Add(120 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := f.ln.Accept(); err == nil {
		c.Close()
		t.Fatal("收尾后仍有额外连接")
	} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatal(err)
	}
}

func TestBatchGroupIsolation(t *testing.T) {
	groups := `{"name":"a","usernameTemplate":"A{{index}}","count":2,"vars":{"slot":2}},
	{"name":"b","usernames":["B1","B2"],"vars":{"slot":5}}`
	steps := groupGate + `,{"id":"act","type":"parallel","branches":[[{"id":"pick","type":"switch_item","slot":"{{slot}}"}],[{"id":"settle","type":"wait","durationMs":100}]]}`
	f := startBatchFixture(t, launchDocument(groups, steps, 4))
	peers := make(map[string]*batchPeer)
	for range 4 {
		p := f.accept(t)
		peers[p.name] = p
	}
	for _, id := range []string{"A1", "A2", "B1", "B2"} {
		if peers[id] == nil {
			t.Fatal("登录成员不符")
		}
	}
	peers["A1"].spawn(t)
	peers["B1"].spawn(t)
	peers["A1"].expectWaiting(t)
	peers["A2"].spawn(t)
	peers["A1"].expectSlots(t, 2)
	peers["A2"].expectSlots(t, 2)
	peers["B1"].expectWaiting(t)
	peers["B2"].spawn(t)
	peers["B1"].expectSlots(t, 5)
	peers["B2"].expectSlots(t, 5)
	f.expectDone(t, "")
	if len(f.report.Branches) != 8 {
		t.Fatal("并发执行丢失分支报告")
	}
	for i, b := range f.report.Branches {
		if b.Bot != i/2+1 || b.Status != "succeeded" {
			t.Fatalf("分支归属错误 %+v", b)
		}
	}
}

func TestBatchQuorumAndLateMember(t *testing.T) {
	for _, release := range []string{`"count","value":2`, `"percent","value":66`} {
		steps := strings.Replace(groupGate, `"all"`, release, 1) + "," + groupPick
		f := startBatchFixture(t, launchDocument(`{"name":"a","usernames":["A","B","C"]}`, steps, 3))
		a, b, c := f.accept(t), f.accept(t), f.accept(t)
		a.spawn(t)
		a.expectWaiting(t)
		b.spawn(t)
		a.expectSlots(t, 2)
		b.expectSlots(t, 2)
		c.spawn(t)
		c.expectSlots(t, 2)
		f.expectDone(t, "")
	}
}

func TestBatchRejoin(t *testing.T) {
	groups := `{"name":"a","usernames":["A","B"],"reconnectAttempts":1,"reconnectDelayMs":30}`
	f := startBatchFixture(t, launchDocument(groups, groupGate+","+groupPick, 2))
	a, b := f.accept(t), f.accept(t)
	a.spawn(t)
	a.expectWaiting(t)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	replacement := f.accept(t)
	if replacement.name != a.name {
		t.Fatal("重入身份改变")
	}
	b.spawn(t)
	b.expectWaiting(t)
	replacement.spawn(t)
	replacement.expectSlots(t, 2)
	b.expectSlots(t, 2)
	f.expectDone(t, "")
}

func TestBatchMissingAndDisconnected(t *testing.T) {
	groups := `{"name":"a","usernames":["A","B"]}`
	for _, drop := range []bool{false, true} {
		f := startBatchFixture(t, launchDocument(groups, strings.Replace(groupGate, "3000", "550", 1)+","+groupPick, 2))
		a, b := f.accept(t), f.accept(t)
		a.spawn(t)
		if drop {
			a.expectWaiting(t)
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			f.expectDone(t, "DISCONNECTED")
		} else {
			a.expectSlots(t)
			f.expectDone(t, "BARRIER_TIMEOUT")
		}
		b.expectSlots(t)
	}
}

func TestBatchCancelAndCapacity(t *testing.T) {
	for _, spacing := range []string{"", `,"batchIntervalMs":4500`} {
		group := `{"name":"a","usernames":["A","B","C"]` + spacing + "}"
		f := startBatchFixture(t, launchDocument(group, groupPick, 2))
		a := f.accept(t)
		var b *batchPeer
		if spacing == "" {
			b = f.accept(t)
		}
		if err := f.ln.SetDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if c, err := f.ln.Accept(); err == nil {
			c.Close()
			t.Fatal("提前启动下一批或超出并发限制")
		} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
			t.Fatal(err)
		}
		f.cancel()
		f.expectDone(t, "RUN_CANCELLED")
		a.expectSlots(t)
		if b != nil {
			b.expectSlots(t)
		}
	}
}

func TestBatchNeverReplayCommittedAction(t *testing.T) {
	groups := `{"name":"a","usernames":["A"],"reconnectAttempts":2}`
	steps := groupPick + `,{"id":"wait","type":"wait","durationMs":3000}`
	f := startBatchFixture(t, launchDocument(groups, steps, 1))
	a := f.accept(t)
	a.spawn(t)
	if !bytes.Equal(configFrame(t, a.r), []byte{0x28, 0, 2}) {
		t.Fatal("断开前对端未收到动作")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	f.expectDone(t, "DISCONNECTED")
}
