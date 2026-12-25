package e2e

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

// TestModProfileAgainstVanillaServer 验证 mod 客户端画像连接普通 Paper/Folia 风格服务端：
// 服务端只完成 vanilla 登录与 configuration 收尾，不发送 Forge/NeoForge 专属握手。
func TestModProfileAgainstVanillaServer(t *testing.T) {
	tests := []struct {
		name     string
		protocol int32
		profile  modproto.SimProfile
	}{
		{name: "fabric-763", protocol: 763, profile: modproto.SimProfile{Loader: modproto.LoaderFabric, Channels: []string{"test:sync"}}},
		{name: "forge-763", protocol: 763, profile: modproto.SimProfile{Loader: modproto.LoaderForge, Mods: []modproto.ModDefinition{{ID: "examplemod", Version: "1.0.0"}}, Channels: []string{"test:sync"}}},
		{name: "neoforge-764", protocol: 764, profile: modproto.SimProfile{Loader: modproto.LoaderNeoForge, Channels: []string{"test:sync"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var framesMu sync.Mutex
			var frames [][]byte
			customPayloads := make(chan string, 16)
			srv := &testkit.MockServer{
				Addr:          "127.0.0.1:0",
				Configuration: test.protocol >= 764,
				OnServerboundFrame: func(_ net.Conn, frame []byte) {
					framesMu.Lock()
					frames = append(frames, append([]byte(nil), frame...))
					framesMu.Unlock()
					if channel, ok := customPayloadChannel(test.protocol, frame); ok {
						select {
						case customPayloads <- channel:
						default:
						}
					}
				},
			}
			if err := srv.Listen(); err != nil {
				t.Fatal(err)
			}
			defer srv.Close()

			b := &bot.Bot{Username: "profilebot", Protocol: test.protocol, SharedReg: version.NewRegistry()}
			b.ModProfile(test.profile)
			if err := b.Connect(srv.BoundAddr().String()); err != nil {
				t.Fatalf("连接普通 mock 服务端失败: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- b.Run() }()
			defer func() {
				b.Close()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("Bot.Run 未退出")
				}
			}()

			// Forge/NeoForge 未收到其专属服务端握手时，普通 vanilla 服务端也应稳定保持连接。
			time.Sleep(200 * time.Millisecond)
			if srv.Connections() != 1 {
				t.Fatalf("连接数=%d", srv.Connections())
			}
			framesMu.Lock()
			frameCount := len(frames)
			framesMu.Unlock()
			if test.protocol >= 764 && frameCount == 0 {
				t.Fatal("普通服务端未观察到 configuration 上行帧")
			}
			select {
			case channel := <-customPayloads:
				if channel != modproto.RegisterChannel && channel != modproto.ClientBrandChannel {
					t.Fatalf("普通服务端收到意外通道 %q", channel)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("普通服务端未收到客户端 mod 宣告")
			}
		})
	}
}

func customPayloadChannel(protocol int32, frame []byte) (string, bool) {
	reg, err := version.NewRegistry().Load(protocol)
	if err != nil {
		return "", false
	}
	packetID, ok := reg.PacketID("play", "toServer", "custom_payload")
	if !ok {
		return "", false
	}
	got, n := readVarint(frame)
	if n <= 0 || int32(got) != packetID || len(frame) <= n {
		return "", false
	}
	length, m := readVarint(frame[n:])
	if m <= 0 || length < 0 || len(frame) < n+m+length {
		return "", false
	}
	return string(frame[n+m : n+m+length]), true
}
