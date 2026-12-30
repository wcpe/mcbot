package bot

import (
	"errors"
	"io"
	"testing"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

func TestForgePlayFullQueue(t *testing.T) {
	// 握手与登录开始连续入队，至少留两个槽，避免测试依赖写协程的启动时机。
	const queueSize = 2
	conn, peer := newPluginTestSession(t, 763, queueSize)
	b := &Bot{Protocol: 763, conn: conn}
	b.ModProfile(modproto.SimProfile{Loader: modproto.LoaderForge})
	// 对端只读首帧的长度，让写协程阻塞在帧体，再填满全部队列槽。
	if err := b.SendPayload("test:sync", []byte{1}); err != nil {
		t.Fatal(err)
	}
	var prefix [1]byte
	if _, err := io.ReadFull(peer, prefix[:]); err != nil {
		t.Fatal(err)
	}
	if prefix[0] != 12 {
		t.Fatal("首帧不是预期的插件消息长度")
	}
	for i := range queueSize {
		if err := b.SendPayload("test:sync", []byte{byte(i + 2)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SendPayload("test:sync", nil); !errors.Is(err, session.ErrQueueFull) {
		t.Fatalf("未在游戏阶段触发队列满: %v", err)
	}
	if !b.handleModPayload("fml:handshake", []byte{5}) || conn.Closed() {
		t.Fatal("无需应答的模组数据不应触发断开")
	}
	b.handleModPayload("fml:handshake", []byte{3})
	if n, err := peer.Read(prefix[:]); n != 0 || err != io.EOF {
		t.Fatalf("必要确认入队失败后，服务端应观察到断开，收到 %d 字节，错误 %v", n, err)
	}
}

func TestStartModConfiguration(t *testing.T) {
	type sentPayload struct {
		channel string
		data    []byte
	}
	tests := []struct {
		name    string
		profile modproto.SimProfile
		want    bool
	}{
		{name: "无画像", profile: modproto.SimProfile{}, want: false},
		{name: "Forge 登录态已协商", profile: modproto.SimProfile{Loader: modproto.LoaderForge}, want: false},
		{name: "Fabric 通道同步", profile: modproto.SimProfile{Loader: modproto.LoaderFabric, Channels: []string{"test:sync"}}, want: true},
		{name: "NeoForge 注册查询", profile: modproto.SimProfile{Loader: modproto.LoaderNeoForge}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := &Bot{}
			if test.profile.Loader != "" || len(test.profile.Channels) > 0 {
				b.ModProfile(test.profile)
			}
			var sent []sentPayload
			err := b.startModConfiguration(func(channel string, payload []byte) error {
				sent = append(sent, sentPayload{channel: channel, data: append([]byte(nil), payload...)})
				return nil
			})
			if err != nil {
				t.Fatalf("首发协商失败: %v", err)
			}
			if !test.want {
				if len(sent) != 0 {
					t.Fatalf("不应发包: %+v", sent)
				}
				return
			}
			if len(sent) != 1 || sent[0].channel != modproto.RegisterChannel {
				t.Fatalf("首发包不符: %+v", sent)
			}
			if test.profile.Loader == modproto.LoaderFabric {
				channels := modproto.ParseChannelRegistration(sent[0].data)
				found := false
				for _, channel := range channels {
					if channel == "test:sync" {
						found = true
					}
				}
				if !found {
					t.Fatalf("Fabric 同步缺自定义通道: %v", channels)
				}
			}
			if test.profile.Loader == modproto.LoaderNeoForge && len(sent[0].data) == 0 {
				t.Fatal("NeoForge 注册查询为空")
			}
		})
	}
}
