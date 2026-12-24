package bot

import (
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/schema"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestBotHandlesStartConfigurationTwice(t *testing.T) {
	reg, err := version.NewRegistry().Load(768)
	if err != nil {
		t.Fatalf("装载协议失败: %v", err)
	}
	serverNet, clientNet := net.Pipe()
	serverConn := session.NewConn(serverNet, 64)
	clientVC := session.NewVersionedConn(session.NewConn(clientNet, 64), reg, 768)
	b := &Bot{
		Username:     "reconfig",
		Protocol:     768,
		conn:         clientVC,
		reg:          reg,
		spawnCh:      make(chan struct{}),
		closed:       make(chan struct{}),
		announceOnce: make(chan struct{}),
	}
	runDone := make(chan error, 1)
	go func() { runDone <- b.Run() }()

	frames := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			payloads, readErr := serverConn.ReadPayload(buf)
			if readErr != nil {
				return
			}
			for _, payload := range payloads {
				frames <- append([]byte(nil), payload...)
			}
		}
	}()

	for round := 0; round < 2; round++ {
		startID, ok := reg.PacketID("play", "toClient", "start_configuration")
		if !ok {
			t.Fatal("协议 768 缺少 play start_configuration")
		}
		if err := serverConn.Send(encodeTestVarInt(startID)); err != nil {
			t.Fatalf("第 %d 次发送 start_configuration 失败: %v", round+1, err)
		}
		nextPacket(t, frames, reg, "play", "toServer", "configuration_acknowledged")
		nextPacket(t, frames, reg, "configuration", "toServer", "settings")
		finishID, ok := reg.PacketID("configuration", "toClient", "finish_configuration")
		if !ok {
			t.Fatal("协议 768 缺少 configuration finish_configuration")
		}
		if err := serverConn.Send(encodeTestVarInt(finishID)); err != nil {
			t.Fatalf("第 %d 次发送 finish_configuration 失败: %v", round+1, err)
		}
		nextPacket(t, frames, reg, "configuration", "toServer", "finish_configuration")
	}

	_ = serverConn.Close()
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("服务端关闭后 Bot.Run 未退出")
	}
}

func nextPacket(
	t *testing.T,
	frames <-chan []byte,
	reg *schema.Registry,
	state, direction, name string,
) []byte {
	t.Helper()
	id, ok := reg.PacketID(state, direction, name)
	if !ok {
		t.Fatalf("缺少包 %s.%s.%s", state, direction, name)
	}
	timeout := time.After(2 * time.Second)
	for {
		select {
		case payload := <-frames:
			got, n := decodeTestVarInt(payload)
			if got == id {
				return payload[n:]
			}
		case <-timeout:
			t.Fatalf("等待包 %s.%s.%s 超时", state, direction, name)
		}
	}
}

func encodeTestVarInt(value int32) []byte {
	unsigned := uint32(value)
	out := make([]byte, 0, 5)
	for {
		part := byte(unsigned & 0x7f)
		unsigned >>= 7
		if unsigned != 0 {
			part |= 0x80
		}
		out = append(out, part)
		if unsigned == 0 {
			return out
		}
	}
}

func decodeTestVarInt(payload []byte) (int32, int) {
	var value uint32
	for i := 0; i < len(payload) && i < 5; i++ {
		part := payload[i]
		value |= uint32(part&0x7f) << (7 * i)
		if part&0x80 == 0 {
			return int32(value), i + 1
		}
	}
	return 0, 0
}
