package bot

import (
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/schema"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

type capturedMotionFrame struct {
	id   int32
	body []byte
}

func captureMotionStep(t *testing.T, b *Bot, server *session.Conn, reg *schema.Registry, frames <-chan []byte) []capturedMotionFrame {
	t.Helper()
	return captureMotionStepAt(t, b, reg, frames, time.Now())
}

func captureMotionStepAt(t *testing.T, b *Bot, reg *schema.Registry, frames <-chan []byte, now time.Time) []capturedMotionFrame {
	t.Helper()
	if err := b.motionStep(now); err != nil {
		t.Fatalf("motionStep 失败: %v", err)
	}
	tickEndID, ok := reg.PacketID("play", "toServer", "tick_end")
	if !ok {
		t.Fatal("协议缺少 tick_end")
	}
	var captured []capturedMotionFrame
	timeout := time.After(2 * time.Second)
	for {
		select {
		case payload := <-frames:
			id, n := readVarintBytes(payload)
			if n == 0 {
				t.Fatalf("帧缺少包 id: %x", payload)
			}
			captured = append(captured, capturedMotionFrame{id: int32(id), body: payload[n:]})
			if int32(id) == tickEndID {
				return captured
			}
		case <-timeout:
			t.Fatal("等待 motionStep 输出超时")
		}
	}
}

func hasCapturedPacket(frames []capturedMotionFrame, id int32) bool {
	for _, frame := range frames {
		if frame.id == id {
			return true
		}
	}
	return false
}

func newMotionLoadedTestBot(t *testing.T, protocol int32, world *WorldStore) (*Bot, *session.Conn, *schema.Registry, <-chan []byte) {
	t.Helper()
	reg, err := version.NewRegistry().Load(protocol)
	if err != nil {
		t.Fatalf("装载协议 %d 失败: %v", protocol, err)
	}
	serverNet, clientNet := net.Pipe()
	server := session.NewConn(serverNet, 64)
	client := session.NewConn(clientNet, 64)
	vc := session.NewVersionedConn(client, reg, protocol)
	frames := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			payloads, err := server.ReadPayload(buf)
			if err != nil {
				return
			}
			for _, payload := range payloads {
				frames <- append([]byte(nil), payload...)
			}
		}
	}()
	t.Cleanup(func() {
		_ = vc.Close()
		_ = server.Close()
	})
	b := &Bot{
		Protocol:    protocol,
		conn:        vc,
		World:       world,
		motionReady: true,
		x:           8.5,
		y:           64,
		z:           8.5,
		onGround:    true,
		MoveHz:      20,
	}
	return b, server, reg, frames
}

func newFlatGroundWorld() *WorldStore {
	world := NewWorldStore()
	var heights [256]int16
	for index := range heights {
		heights[index] = 64
	}
	world.SetChunk(0, 0, &heights)
	return world
}

func TestMotionStepSendsPlayerLoadedAfterSpawnGround(t *testing.T) {
	const protocol = int32(769)
	b, server, reg, frames := newMotionLoadedTestBot(t, protocol, newFlatGroundWorld())
	b.waitingLoad = true
	loadedID, ok := reg.PacketID("play", "toServer", "player_loaded")
	if !ok {
		t.Fatal("协议 769 缺少 player_loaded")
	}

	first := captureMotionStep(t, b, server, reg, frames)
	if !hasCapturedPacket(first, loadedID) {
		t.Fatal("已获得地面高度后应立即发送 player_loaded")
	}
	if b.waitingLoad {
		t.Fatal("发送 player_loaded 后应清除等待标记")
	}
	second := captureMotionStep(t, b, server, reg, frames)
	if hasCapturedPacket(second, loadedID) {
		t.Fatal("player_loaded 每个登录/重生阶段只应发送一次")
	}
}

func TestMotionStepPlayerLoadedFallsBackAtOneSecond(t *testing.T) {
	const protocol = int32(769)
	b, server, reg, frames := newMotionLoadedTestBot(t, protocol, NewWorldStore())
	b.waitingLoad = true
	loadedID, ok := reg.PacketID("play", "toServer", "player_loaded")
	if !ok {
		t.Fatal("协议 769 缺少 player_loaded")
	}

	first := captureMotionStep(t, b, server, reg, frames)
	if hasCapturedPacket(first, loadedID) || !b.waitingLoad {
		t.Fatal("尚无地面且未到 20 tick 时不得提前发送 player_loaded")
	}
	b.physTickCount = 19
	fallback := captureMotionStep(t, b, server, reg, frames)
	if !hasCapturedPacket(fallback, loadedID) || b.waitingLoad {
		t.Fatal("无地面时第 20 tick 应兜底发送 player_loaded")
	}
}

func TestMotionStepProtocol768NeverSendsPlayerLoaded(t *testing.T) {
	const protocol = int32(768)
	b, server, reg, frames := newMotionLoadedTestBot(t, protocol, newFlatGroundWorld())
	if _, ok := reg.PacketID("play", "toServer", "player_loaded"); ok {
		t.Fatal("协议 768 不应存在 player_loaded")
	}
	captured := captureMotionStep(t, b, server, reg, frames)
	tickEndID, _ := reg.PacketID("play", "toServer", "tick_end")
	if !hasCapturedPacket(captured, tickEndID) {
		t.Fatal("协议 768 仍应发送 tick_end")
	}
}
