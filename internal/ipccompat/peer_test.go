//go:build ipccompat

package ipccompat

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
)

// 对端使用独立的 763 / 767 帧，不能从被测能力表反推包号或动作结果。
type gamePeer struct {
	net.Conn
	r        *bufio.Reader
	protocol int32
	teleport byte
}

func (p *gamePeer) read(t *testing.T) []byte {
	t.Helper()
	n, err := binary.ReadUvarint(p.r)
	if err == io.EOF {
		return nil
	}
	if err != nil || n < 1 || n > 4096 {
		t.Fatalf("游戏对端读帧失败，长度 %d，错误 %v", n, err)
	}
	frame := make([]byte, n)
	if _, err := io.ReadFull(p.r, frame); err != nil {
		t.Fatal(err)
	}
	return frame
}

func (p *gamePeer) send(t *testing.T, body []byte) {
	t.Helper()
	if _, err := p.Write(append(binary.AppendUvarint(nil, uint64(len(body))), body...)); err != nil {
		t.Fatal(err)
	}
}

func login(t *testing.T, ln *net.TCPListener, cmd ipcclient.Command, reject bool) *gamePeer {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	p := &gamePeer{Conn: conn, r: bufio.NewReader(conn), protocol: cmd.EffectiveGameProtocol()}
	if !bytes.HasPrefix(p.read(t), binary.AppendUvarint([]byte{0}, uint64(p.protocol))) ||
		!bytes.HasPrefix(p.read(t), append([]byte{0, byte(len(cmd.Username))}, cmd.Username...)) {
		t.Fatal("握手协议或登录身份不匹配")
	}
	if reject {
		const reason = `{"text":"fixture refused"}`
		p.send(t, append([]byte{0, byte(len(reason))}, reason...))
		if p.read(t) != nil {
			t.Fatal("登录被拒后仍收到游戏数据")
		}
		return p
	}
	body := append([]byte{2}, make([]byte, 16)...)
	body = append(body, byte(len(cmd.Username)))
	body = append(body, cmd.Username...)
	body = append(body, 0)
	switch p.protocol {
	case 763:
		p.send(t, body)
	case 767:
		// 刻意等待控制端读到 login 后再完成配置，检验 login 和 connected 的真实边界。
		p.send(t, append(body, 0))
		if !bytes.Equal(p.read(t), []byte{3}) || !bytes.HasPrefix(p.read(t), []byte{0}) {
			t.Fatal("缺少登录确认或配置阶段的客户端设置")
		}
	default:
		t.Fatalf("夹具未定义协议 %d 的握手", p.protocol)
	}
	return p
}

// 位置确认是同步点。其间可穿插移动和挖掘，不能跳过意外切槽、插件消息或重复确认。
func (p *gamePeer) expect(t *testing.T, want []byte) {
	t.Helper()
	slot, payload := byte(0x28), byte(0x0d)
	if p.protocol == 767 {
		slot, payload = 0x2f, 0x12
	}
	for {
		frame := p.read(t)
		if len(frame) == 0 || frame[0] == slot || frame[0] == payload || frame[0] == 0 {
			if !bytes.Equal(frame, want) {
				t.Fatalf("协议 %d 的控制帧不符，期望包号 %x、%d 字节，收到 %d 字节", p.protocol, want[0], len(want), len(frame))
			}
			return
		}
	}
}

func (p *gamePeer) apply(t *testing.T, op peerOp) {
	t.Helper()
	switch op.Op {
	case "finish":
		p.send(t, []byte{3})
		if !bytes.Equal(p.read(t), []byte{3}) {
			t.Fatal("未确认配置结束")
		}
	case "drop":
		_ = p.Close()
	case "payload", "expect_payload":
		// 上下行内容分别取自独立的对端步骤，不从刚读到的请求构造回复。
		in, out := byte(0x17), byte(0x0d)
		if p.protocol == 767 {
			in, out = 0x19, 0x12
		}
		data, err := base64.StdEncoding.DecodeString(*op.DataBase64)
		if err != nil {
			t.Fatal("对端插件消息编码无效")
		}
		body := binary.AppendUvarint([]byte{in}, uint64(len(op.Channel)))
		body = append(body, op.Channel...)
		body = append(body, data...)
		if op.Op == "expect_payload" {
			body[0] = out
			p.expect(t, body)
		} else {
			p.send(t, body)
		}
	case "slot":
		id := byte(0x28)
		if p.protocol == 767 {
			id = 0x2f
		}
		p.expect(t, []byte{id, 0, *op.Slot})
	case "system", "overlay":
		// 直接按服务端格式写入独立下行帧。763 使用 JSON 文本，767 使用匿名 NBT 字符串。
		var body []byte
		if p.protocol == 763 {
			raw, err := json.Marshal(op.Text)
			if err != nil {
				t.Fatal(err)
			}
			body = binary.AppendUvarint([]byte{0x64}, uint64(len(raw)))
			body = append(body, raw...)
		} else {
			body = binary.BigEndian.AppendUint16([]byte{0x6c, 8}, uint16(len(op.Text)))
			body = append(body, op.Text...)
		}
		var overlay byte
		if op.Op == "overlay" {
			overlay = 1
		}
		p.send(t, append(body, overlay))
	case "block":
		body := binary.BigEndian.AppendUint64([]byte{0x0a}, 7<<38|3<<12|65)
		p.send(t, append(body, 19))
	case "position":
		p.teleport++
		body := make([]byte, 35)
		body[0], body[34] = 0x3c, p.teleport
		if p.protocol == 767 {
			body[0] = 0x40
		}
		binary.BigEndian.PutUint64(body[1:], math.Float64bits(float64(p.teleport)))
		binary.BigEndian.PutUint64(body[9:], math.Float64bits(65))
		p.send(t, body)
		p.expect(t, []byte{0, p.teleport})
	case "respawn":
		const world = "\x13minecraft:overworld"
		body := append([]byte{0x41}, world...)
		if p.protocol == 767 {
			body = []byte{0x47, 0}
		}
		body = append(body, world...)
		body = append(body, make([]byte, 8)...)
		if p.protocol == 767 {
			p.send(t, append(body, 0, 0xff, 0, 0, 0, 0, 1))
		} else {
			p.send(t, append(body, 0, 0xff, 0, 0, 1, 0, 0))
		}
	default:
		t.Fatalf("未定义的对端操作 %q", op.Op)
	}
}

func sessionPeer(t *testing.T) (string, func(step)) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	peers := make(map[string]*gamePeer)
	return ln.Addr().String(), func(s step) {
		for _, op := range s.Peer {
			if op.Op == "login" || op.Op == "reject" {
				if len(s.Send) != 1 || s.Send[0].Cmd != "spawn" || s.Send[0].ID != op.ID {
					t.Fatal("对端登录与创建命令不匹配")
				}
				peers[op.ID] = login(t, ln, s.Send[0], op.Op == "reject")
				continue
			}
			p := peers[op.ID]
			if p == nil {
				t.Fatalf("未知对端 %q", op.ID)
			}
			p.apply(t, op)
		}
	}
}
