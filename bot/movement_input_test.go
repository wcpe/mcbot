package bot

import (
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestMotionStepReportsJumpInput(t *testing.T) {
	tests := []struct {
		name     string
		autoJump bool
		wantMask byte
	}{
		{name: "manual_jump", wantMask: 16},
		{name: "auto_jump_while_forward", autoJump: true, wantMask: 1 | 16},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg, err := version.NewRegistry().Load(768)
			if err != nil {
				t.Fatalf("装载协议失败: %v", err)
			}
			server, client := net.Pipe()
			defer server.Close()
			vc := session.NewVersionedConn(session.NewConn(client, 64), reg, 768)
			world := NewWorldStore()
			var heights [256]int16
			for i := range heights {
				heights[i] = 64
			}
			if tt.autoJump {
				heights[8*16+9] = 65
			}
			world.SetChunk(0, 0, &heights)

			b := &Bot{
				Protocol:    768,
				conn:        vc,
				World:       world,
				x:           8.5,
				y:           64,
				z:           8.5,
				onGround:    true,
				motionReady: true,
				MoveHz:      20,
			}
			if tt.autoJump {
				b.goal = movementGoal{x: 9.5, z: 8.5, speed: 0.215, until: time.Now().Add(time.Second)}
			} else if !b.Jump() {
				t.Fatal("贴地跳跃应成功")
			}

			frames := make(chan []byte, 16)
			done := make(chan struct{})
			go func() {
				defer close(done)
				reader := session.NewConn(server, 64)
				buf := make([]byte, 4096)
				for {
					payloads, err := reader.ReadPayload(buf)
					if err != nil {
						return
					}
					for _, payload := range payloads {
						frames <- append([]byte(nil), payload...)
					}
				}
			}()
			if err := b.motionStep(time.Now()); err != nil {
				t.Fatalf("motionStep 失败: %v", err)
			}

			id, ok := reg.PacketID("play", "toServer", "player_input")
			if !ok {
				t.Fatal("协议 768 缺少 player_input")
			}
			found := false
			timeout := time.After(2 * time.Second)
		wait:
			for !found {
				select {
				case payload := <-frames:
					if len(payload) >= 2 && int32(payload[0]) == id {
						found = true
						if payload[1] != tt.wantMask {
							t.Fatalf("player_input 掩码 got %#x want %#x", payload[1], tt.wantMask)
						}
					}
				case <-timeout:
					break wait
				}
			}
			if !found {
				t.Fatal("未发送 player_input")
			}
			_ = vc.Close()
			<-done
		})
	}
}
