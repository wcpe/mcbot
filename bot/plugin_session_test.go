package bot

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// 对端恰好读取当前帧，不预读后续数据，以便队列满测试能精确阻塞在帧体。
func readPluginFrame(t *testing.T, peer net.Conn) []byte {
	t.Helper()
	var prefix [binary.MaxVarintLen32]byte
	for i := range prefix {
		if _, err := io.ReadFull(peer, prefix[i:i+1]); err != nil {
			t.Fatalf("读取插件测试帧长度失败: %v", err)
		}
		if prefix[i]&0x80 == 0 {
			break
		}
	}
	n, k := binary.Uvarint(prefix[:])
	if k <= 0 || n == 0 || n > 65536 {
		t.Fatalf("插件测试帧长度异常: %d", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(peer, body); err != nil {
		t.Fatal(err)
	}
	return body
}

func expectPluginFrame(t *testing.T, peer net.Conn, want []byte) {
	t.Helper()
	if body := readPluginFrame(t, peer); !bytes.Equal(body, want) {
		t.Fatalf("包字段或顺序不符，期望 %#x 长度 %d，收到 %#x 长度 %d", want[0], len(want), body[0], len(body))
	}
}

func sendPluginFrame(t *testing.T, peer net.Conn, body []byte) {
	t.Helper()
	if len(body) == 0 || len(body) >= 128 {
		t.Fatal("测试帧长度应为 1..127 字节")
	}
	frame := append([]byte{byte(len(body))}, body...)
	if n, err := peer.Write(frame); err != nil || n != len(frame) {
		t.Fatalf("写入测试帧失败: %v", err)
	}
}

// 协议 768 的客户端设置含末尾粒子选项，视距缺省为 10。
const pluginSettings768 = "\x00\x05en_us\x0a\x00\x01\x7f\x01\x00\x01\x00"

// 从实际会话入口进入 play，不能用裸连接替代登录或配置。763 登录后直达，
// 768 必须先完成登录确认、客户端设置和配置结束确认。
func newPluginTestSession(t *testing.T, protocol int32, queue int) (*session.VersionedConn, net.Conn) {
	t.Helper()
	reg, err := version.NewRegistry().Load(protocol)
	if err != nil {
		t.Fatal(err)
	}
	raw, peer := net.Pipe()
	c := session.NewConn(raw, queue)
	t.Cleanup(func() { _ = peer.Close(); _ = c.Close() })
	deadline := time.Now().Add(10 * time.Second)
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	vc := session.NewVersionedConn(c, reg, protocol)
	done := make(chan error, 1)
	go func() {
		_, err := session.PerformHandshakeAndLogin(c, session.LoginRequest{
			ProtocolVersion: protocol, Address: "localhost", Port: 25565, Username: "Probe",
		})
		if err == nil && protocol >= 764 {
			err = vc.SendClientInformation(0)
		}
		if err == nil {
			err = session.TraverseConfiguration(c, reg, protocol, nil)
		}
		done <- err
	}()
	switch protocol {
	case 763:
		expectPluginFrame(t, peer, []byte("\x00\xfb\x05\x09localhost\x63\xdd\x02"))
		expectPluginFrame(t, peer, []byte("\x00\x05Probe\x00"))
	case 768:
		expectPluginFrame(t, peer, []byte("\x00\x80\x06\x09localhost\x63\xdd\x02"))
		expectPluginFrame(t, peer, append([]byte("\x00\x05Probe"), make([]byte, 16)...))
	default:
		t.Fatalf("未定义协议 %d 的独立样本", protocol)
	}
	success := append([]byte{2}, make([]byte, 16)...)
	sendPluginFrame(t, peer, append(success, "\x05Probe\x00"...))
	if protocol == 768 {
		expectPluginFrame(t, peer, []byte{3})
		expectPluginFrame(t, peer, []byte(pluginSettings768))
		sendPluginFrame(t, peer, []byte{3})
		expectPluginFrame(t, peer, []byte{3})
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if vc.State() != session.StatePlay {
		t.Fatal("尚未完成游戏阶段握手")
	}
	return vc, peer
}
