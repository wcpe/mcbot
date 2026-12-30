package bot

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

func startReconfigBot(t *testing.T, profile modproto.SimProfile) (*Bot, net.Conn, <-chan error) {
	t.Helper()
	vc, peer := newPluginTestSession(t, 768, 64)
	b := &Bot{
		Username: "Probe", Protocol: 768, conn: vc, reg: vc.Reg,
		spawnCh: make(chan struct{}), closed: make(chan struct{}), announceOnce: make(chan struct{}),
	}
	if profile.Loader != "" {
		b.ModProfile(profile)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()
	return b, peer, done
}

func TestBotHandlesStartConfigurationTwice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fabric bool
	}{{"vanilla", false}, {"fabric", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var profile modproto.SimProfile
			if tc.fabric {
				profile = modproto.SimProfile{Loader: modproto.LoaderFabric, Channels: []string{"demo:cfg"}}
			}
			b, peer, done := startReconfigBot(t, profile)
			vc := b.conn
			for round := byte(1); round <= 2; round++ {
				send, err := vc.PlayPayloadSender()
				if err != nil {
					t.Fatal(err)
				}
				if err := b.SendPayload(modproto.RegisterChannel, []byte("demo:play")); err != nil {
					t.Fatal(err)
				}
				expectPluginFrame(t, peer, []byte("\x14\x12minecraft:registerdemo:play"))
				// 对端公告与本地声明相互独立。用同一连接上的心跳应答确认前序公告已处理。
				sendPluginFrame(t, peer, []byte("\x19\x12minecraft:registerdemo:peer"))
				sendPluginFrame(t, peer, []byte{0x27, 0, 0, 0, 0, 0, 0, 0, round})
				expectPluginFrame(t, peer, []byte{0x1a, 0, 0, 0, 0, 0, 0, 0, round})
				if s := vc.PluginChannels(); !slices.Equal(s.Local, []string{"demo:play"}) || !slices.Equal(s.Peer, []string{"demo:peer"}) {
					t.Fatal("本轮游戏阶段的双向频道记录不符")
				}

				// 协议 768 的独立参考顺序。设置必须紧跟重配置确认，不能混入上一轮消息。
				sendPluginFrame(t, peer, []byte{0x70})
				expectPluginFrame(t, peer, []byte{0x0e})
				expectPluginFrame(t, peer, []byte(pluginSettings768))
				if tc.fabric {
					expectPluginFrame(t, peer, []byte("\x02\x12minecraft:registerdemo:cfg\x00"))
				}
				if err := b.SendPayload("demo:play", nil); !errors.Is(err, session.ErrPayloadPhase) {
					t.Fatalf("第 %d 轮配置期间应拒绝游戏消息: %v", round, err)
				}
				sendPluginFrame(t, peer, []byte{0x03})
				expectPluginFrame(t, peer, []byte{0x03})
				if s := vc.PluginChannels(); s.Phase != session.StatePlay || len(s.Local) != 0 || len(s.Peer) != 0 {
					t.Fatal("新游戏阶段继承了上一轮频道")
				}
				if err := send("demo:play", nil); !errors.Is(err, session.ErrPayloadPhase) {
					t.Fatal("旧发送函数在新一轮恢复了写权限")
				}
				// 新一轮的首条真实业务帧同时验证旧发送请求没有写上网络。
				if err := b.SendPayload("demo:play", []byte{0, round}); err != nil {
					t.Fatal(err)
				}
				expectPluginFrame(t, peer, append([]byte("\x14\x09demo:play\x00"), round))
			}
			_ = peer.Close()
			select {
			case err := <-done:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("对端关闭后收到意外错误: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("服务端关闭后 Bot.Run 未退出")
			}
		})
	}
}

// 配置下行可以大于 32,767 字节。应答超过上行限制时，不能继续确认配置结束。
func TestNeoForgeConfigurationRejectsOversizedReply(t *testing.T) {
	_, peer, done := startReconfigBot(t, modproto.SimProfile{Loader: modproto.LoaderNeoForge})
	sendPluginFrame(t, peer, []byte{0x70})
	expectPluginFrame(t, peer, []byte{0x0e})
	expectPluginFrame(t, peer, []byte(pluginSettings768))
	frame := readPluginFrame(t, peer)
	if !bytes.HasPrefix(frame, []byte("\x02\x12minecraft:register")) || !bytes.Contains(frame, []byte("neoforge:register\x00")) {
		t.Fatal("未收到 NeoForge 配置公告")
	}
	sendPluginFrame(t, peer, []byte("\x01\x16neoforge:feature_flags"))
	expectPluginFrame(t, peer, []byte("\x02\x1aneoforge:feature_flags_ack"))

	// 服务端列出 1024 个带版本号的配置组件，游戏阶段组件为空。应答需镜像该列表。
	query := []byte("\x01\x11neoforge:register")
	query = binary.AppendUvarint(query, 1024)
	for i := range 1024 {
		id := fmt.Sprintf("example:component/number_%04d", i)
		query = append(query, byte(len(id)))
		query = append(query, id...)
		query = append(query, 1, 1, '1', 0, 1)
	}
	query = append(query, 0)
	// 同批送达配置结束请求，验证失败后没有发出任何后续确认。
	data := append(binary.AppendUvarint(nil, uint64(len(query))), query...)
	data = append(data, 1, 3)
	if _, err := peer.Write(data); err != nil {
		t.Fatal(err)
	}
	var first [1]byte
	if n, err := peer.Read(first[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal("应答被拒后仍然发包或未关闭连接")
	}
	select {
	case err := <-done:
		if !errors.Is(err, session.ErrPayloadTooLarge) {
			t.Fatalf("未保留载荷超限错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("应答失败后 Bot.Run 未退出")
	}
}
