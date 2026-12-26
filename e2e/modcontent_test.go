// mock mod 内容端到端验证：testkit 假服务器讲 testmod:sync 协议，
// bot 侧以 SendPayload/SubscribePayload 公共 API 实现样例 mod 客户端
// 对接逻辑（ping→pong 回显），双向字节级断言。
//
// 本文件同时是「自己做协议对接 mock mod 内容」的参考实现：
// 任何自定义 mod 协议按此模式——订阅通道、解码负载、按需应答。
package e2e

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

// testmod 客户端对接实现——样例 mock mod 协议处理器。
// 协议规格（与 testkit 服务端镜像）：
//
//	S→C ping: varint(1) + varint(pingId) + int64be(timestamp)
//	C→S pong: varint(2) + varint(pingId 回显) + int64be(timestamp 回显)
type testmodClient struct {
	bot *bot.Bot
	// 观测记录（测试断言面）
	pings  int
	ponged int
}

func newTestmodClient(b *bot.Bot) *testmodClient {
	c := &testmodClient{bot: b}
	b.SubscribePayload(testkit.TestmodSyncChannel, c.handle)
	return c
}

func (c *testmodClient) handle(channel string, data []byte) bool {
	msgType, n := readVarint(data)
	if n <= 0 {
		return true // 本通道畸形包亦消费——不上溢到其他订阅者
	}
	switch msgType {
	case 1: // ping
		c.pings++
		pingID, m := readVarint(data[n:])
		if m <= 0 || len(data) < n+m+8 {
			return true
		}
		ts := data[n+m : n+m+8]
		pong := appendVarint(nil, 2)
		pong = appendVarint(pong, pingID)
		pong = append(pong, ts...)
		if err := c.bot.SendPayload(testkit.TestmodSyncChannel, pong); err == nil {
			c.ponged++
		}
	}
	return true
}

func readVarint(buf []byte) (int, int) {
	var v int
	for i := 0; i < 5 && i < len(buf); i++ {
		v |= int(buf[i]&0x7f) << (7 * i)
		if buf[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, -1
}

func appendVarint(b []byte, v int) []byte {
	for {
		x := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			x |= 0x80
		}
		b = append(b, x)
		if v == 0 {
			return b
		}
	}
}

// TestModContentPingPong mock mod 内容全链路：
// mock 服发 ping → bot 样例 mod 客户端解码并 pong 回显 → 服务端字节级验证通过。
func TestModContentPingPong(t *testing.T) {
	validated := make(chan bool, 1)
	srv := &testkit.MockServer{
		Addr:       "127.0.0.1:0",
		ModContent: true,
		OnModValidation: func(conn net.Conn, pass bool, detail string) {
			t.Logf("mod 验证: pass=%v detail=%s", pass, detail)
			validated <- pass
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer srv.Close()

	b := &bot.Bot{
		Username:  "modbot",
		Protocol:  763,
		SharedReg: version.NewRegistry(),
	}
	tc := newTestmodClient(b)
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()

	select {
	case pass := <-validated:
		if !pass {
			t.Error("服务端侧 mod 内容验证失败")
		}
	case <-time.After(5 * time.Second):
		t.Error("mod 验证超时——ping 未到达或 pong 未回")
	}

	// 服务端收到 pong 时，客户端回调可能还没更新计数。等收包循环退出后再读取。
	b.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bot 收包循环退出超时")
	}
	if t.Failed() {
		return
	}
	if tc.pings == 0 {
		t.Errorf("bot 侧未收到 ping")
	}
	if tc.ponged == 0 {
		t.Errorf("bot 侧未发出 pong")
	}
	if pass, fail := srv.ModStats(); pass != 1 || fail != 0 {
		t.Errorf("服务端验证计数异常 pass=%d fail=%d", pass, fail)
	}
}

// TestModContentUplinkFreeform 自由上行验证：mod 业务主动上行
// 任意负载字节（插件消息/数据同步推送形态），链路无错即契约保持。
func TestModContentUplinkFreeform(t *testing.T) {
	srv := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := srv.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer srv.Close()

	b := &bot.Bot{
		Username:  "upbot",
		Protocol:  763,
		SharedReg: version.NewRegistry(),
	}
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()
	defer func() {
		b.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}()
	time.Sleep(200 * time.Millisecond)

	// 多通道多形态负载：模拟真实 mod 的异构协议流量
	var v [8]byte
	binary.BigEndian.PutUint64(v[:], uint64(time.Now().UnixMilli()))
	cases := []struct {
		channel string
		data    []byte
	}{
		{"testmod:sync", append(appendVarint(nil, 3), v[:]...)}, // 数据推送型
		{"mymod:config", []byte{0x01, 0x02, 0x03}},              // 原始字节型
		{"bigmod:blob", make([]byte, 4096)},                     // 大负载型
	}
	for _, c := range cases {
		if err := b.SendPayload(c.channel, c.data); err != nil {
			t.Errorf("上行 %s 失败: %v", c.channel, err)
		}
	}
}

// TestModContentNegativeNoResponder 反例验证：不应答的 bot 必须被判
// 验证失败——证明 ping/pong 验证非空转（harness 有判别力）。
func TestModContentNegativeNoResponder(t *testing.T) {
	validated := make(chan bool, 1)
	srv := &testkit.MockServer{
		Addr:       "127.0.0.1:0",
		ModContent: true,
		OnModValidation: func(conn net.Conn, pass bool, detail string) {
			validated <- pass
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer srv.Close()

	// 不挂 testmod 客户端——ping 到达无人应答
	b := &bot.Bot{
		Username:  "deafbot",
		Protocol:  763,
		SharedReg: version.NewRegistry(),
	}
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()
	defer func() {
		b.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}()

	select {
	case pass := <-validated:
		if pass {
			t.Fatalf("无应答 bot 竟通过验证——harness 判别力失效")
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("验证超时未判负")
	}
}
