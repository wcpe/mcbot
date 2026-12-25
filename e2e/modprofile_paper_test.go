package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
)

// 测试对端只实现用到的未压缩帧，不依赖客户端的 schema、宣告编码或未发布的 testkit。
type profilePeer struct {
	t *testing.T
	net.Conn
	reader *bufio.Reader
}

func connectProfile(t *testing.T, protocol int32, loader modproto.LoaderKind) *profilePeer {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(8 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	b := &bot.Bot{Username: "profilebot", Protocol: protocol}
	b.ModProfile(modproto.SimProfile{
		Loader: loader, Channels: []string{"test:sync"},
		Mods: []modproto.ModDefinition{{ID: "examplemod", Version: "1.0.0"}},
	})
	done := make(chan error, 1)
	go func() {
		if err := b.ConnectContext(ctx, ln.Addr().String()); err != nil {
			done <- err
			return
		}
		done <- b.Run()
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if t.Failed() {
				t.Logf("客户端退出：%v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("关闭连接后客户端未退出")
		}
	})
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	peer := &profilePeer{t, conn, bufio.NewReader(conn)}
	handshake := peer.read(0)
	id, n := readVarint(handshake)
	if n <= 0 || int32(id) != protocol {
		t.Fatalf("握手协议号错误：%x", handshake)
	}
	address := "127.0.0.1"
	if loader == modproto.LoaderForge {
		address += "\x00FML3\x00"
	}
	if len(handshake) != n+1+len(address)+3 || int(handshake[n]) != len(address) || string(handshake[n+1:len(handshake)-3]) != address || handshake[len(handshake)-1] != 2 {
		t.Fatalf("握手地址或目标状态错误：%x", handshake)
	}
	start := peer.read(0)
	if !bytes.HasPrefix(start, []byte("\x0aprofilebot")) {
		t.Fatalf("登录开始包错误：%x", start)
	}
	return peer
}

func (p *profilePeer) send(id byte, body []byte) {
	p.t.Helper()
	frame := appendVarint(nil, len(body)+1)
	frame = append(frame, id)
	frame = append(frame, body...)
	if _, err := p.Write(frame); err != nil {
		p.t.Fatalf("发送包 %#x 失败：%v", id, err)
	}
}

// 本测试使用的包号均为单字节。按阶段逐帧读取，不能把登录确认当成配置确认。
func (p *profilePeer) read(id byte) []byte {
	p.t.Helper()
	size, err := binary.ReadUvarint(p.reader)
	if err != nil || size < 1 || size > 1<<20 {
		p.t.Fatalf("等待包 %#x 时帧长度无效：%d, %v", id, size, err)
	}
	frame := make([]byte, size)
	if _, err := io.ReadFull(p.reader, frame); err != nil || frame[0] != id {
		p.t.Fatalf("期望包 %#x，收到 %x, %v", id, frame, err)
	}
	return frame[1:]
}

func (p *profilePeer) registration(id byte, required ...string) {
	p.t.Helper()
	const prefix = "\x12minecraft:register"
	packet := string(p.read(id))
	if !strings.HasPrefix(packet, prefix) {
		p.t.Fatalf("未收到通道注册：%q", packet)
	}
	channels := strings.Split(strings.TrimSuffix(packet[len(prefix):], "\x00"), "\x00")
	for _, ch := range required {
		if !slices.Contains(channels, ch) {
			p.t.Fatalf("注册列表缺少 %q：%q", ch, channels)
		}
	}
}

// 普通服务器没有模组握手；只有实际收到 play 宣告并成功完成后续心跳才算兼容。
func TestModProfileAgainstVanillaServer(t *testing.T) {
	for _, wire := range []struct {
		protocol                          int32
		configPayload, finish             byte
		position, positionLook            byte
		playPayload, keepAlive, keepReply byte
	}{
		{763, 0, 0, 0x3c, 0x15, 0x0d, 0x23, 0x12}, // 1.20.1
		{764, 1, 2, 0x3e, 0x17, 0x0f, 0x24, 0x14}, // 1.20.2 配置阶段边界
		{767, 2, 3, 0x40, 0x1b, 0x12, 0x26, 0x18}, // 1.21/1.21.1
	} {
		for _, loader := range []modproto.LoaderKind{modproto.LoaderFabric, modproto.LoaderForge, modproto.LoaderNeoForge} {
			t.Run(fmt.Sprintf("%s-%d", loader, wire.protocol), func(t *testing.T) {
				p := connectProfile(t, wire.protocol, loader)
				login := append(make([]byte, 16), "\x0aprofilebot\x00"...)
				if wire.protocol == 767 {
					login = append(login, 0) // 此版有严格错误处理标记。
				}
				p.send(2, login)
				if wire.protocol >= 764 {
					if len(p.read(3)) != 0 || len(p.read(0)) == 0 {
						t.Fatal("缺少登录确认或客户端设置")
					}
					switch loader {
					case modproto.LoaderFabric:
						p.registration(wire.configPayload, "test:sync")
					case modproto.LoaderNeoForge:
						p.registration(wire.configPayload, "test:sync", "neoforge:register")
					}
					p.send(wire.finish, nil)
					if len(p.read(wire.finish)) != 0 {
						t.Fatal("配置确认不应有包体")
					}
				}
				// 首次位置校正触发宣告，不能靠兜底定时器或历史连接数判定成功。
				p.send(wire.position, append(make([]byte, 33), 42))
				if !bytes.Equal(p.read(0), []byte{42}) {
					t.Fatal("传送确认编号不符")
				}
				if len(p.read(wire.positionLook)) != 33 {
					t.Fatal("传送后未同步位置和视角")
				}
				want := []string{"test:sync"}
				switch loader {
				case modproto.LoaderForge:
					want = append(want, "fml:handshake", "fml:play")
				case modproto.LoaderNeoForge:
					want = append(want, "neoforge:network", "neoforge:handshake")
				}
				p.registration(wire.playPayload, want...)
				brand := "\x0fminecraft:brand" + string(byte(len(loader))) + string(loader)
				if got := string(p.read(wire.playPayload)); got != brand {
					t.Fatalf("品牌包不符：%q，期望 %q", got, brand)
				}
				nonce := []byte{1, 2, 3, 4, 5, 6, 7, 8}
				p.send(wire.keepAlive, nonce)
				if !bytes.Equal(p.read(wire.keepReply), nonce) {
					t.Fatal("宣告后心跳未原样返回")
				}
			})
		}
	}
}
