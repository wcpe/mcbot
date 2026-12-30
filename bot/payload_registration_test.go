package bot

import (
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/wcpe/mcproto/session"
)

func TestChannelDeclarationOrder(t *testing.T) {
	var offline Bot
	if offline.ChannelRegistered("demo:reply") || !errors.Is(offline.SetChannelRegistration("demo:reply", true), session.ErrConnClosed) ||
		!errors.Is(offline.SendPayload("demo:request", nil), session.ErrConnClosed) {
		t.Fatal("未连接的 Bot 不得接受插件消息")
	}
	conn, peer := newPluginTestSession(t, 763, 8)
	b := &Bot{Protocol: 763, conn: conn}
	for _, name := range []string{"", "demo:bad\x00demo:new", "minecraft:register", "minecraft:unregister", "Upper:name"} {
		if err := b.SetChannelRegistration(name, true); !errors.Is(err, session.ErrPayloadChannel) {
			t.Fatal("非法名称未拒绝")
		}
	}
	// 多个调用者同时更改同一声明，随后用不同业务帧确认没有重复写入。
	for _, register := range []bool{true, false} {
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if err := b.SetChannelRegistration("demo:reply", register); err != nil {
					t.Errorf("并发声明失败 %v", err)
				}
			})
		}
		wg.Wait()
		if b.ChannelRegistered("demo:reply") != register || b.ChannelRegistered("demo:other") {
			t.Fatal("本地频道状态不符")
		}
		if register {
			expectPluginFrame(t, peer, []byte("\x0d\x12minecraft:registerdemo:reply\x00"))
		} else {
			expectPluginFrame(t, peer, []byte("\x0d\x14minecraft:unregisterdemo:reply\x00"))
		}
		if err := b.SendPayload("demo:req", []byte{0xff, 0}); err != nil {
			t.Fatal(err)
		}
		expectPluginFrame(t, peer, []byte("\x0d\x08demo:req\xff\x00"))
	}
}

func TestChannelDeclarationRawChanges(t *testing.T) {
	conn, peer := newPluginTestSession(t, 763, 8)
	b := &Bot{Protocol: 763, conn: conn}
	if b.ChannelRegistered("demo:profile") {
		t.Fatal("初始频道快照非空")
	}
	// 画像和 SDK 的批量公告走 SendPayload，必须和单频道操作共用最新的游戏阶段声明。
	if err := b.SendPayload("minecraft:register", []byte("demo:profile\x00demo:other")); err != nil {
		t.Fatal(err)
	}
	expectPluginFrame(t, peer, []byte("\x0d\x12minecraft:registerdemo:profile\x00demo:other"))
	if !b.ChannelRegistered("demo:profile") || !b.ChannelRegistered("demo:other") {
		t.Fatal("批量公告未更新本地快照")
	}
	if err := b.SetChannelRegistration("demo:profile", true); err != nil {
		t.Fatal(err)
	}
	if err := b.SendPayload("minecraft:unregister", []byte("demo:profile")); err != nil {
		t.Fatal(err)
	}
	expectPluginFrame(t, peer, []byte("\x0d\x14minecraft:unregisterdemo:profile"))
	if b.ChannelRegistered("demo:profile") || !b.ChannelRegistered("demo:other") {
		t.Fatal("撤销单个频道影响了其他频道")
	}
	b.Close()
	if b.ChannelRegistered("demo:other") {
		t.Fatal("连接关闭后仍使用旧声明")
	}
}

func TestChannelDeclarationQueueFailure(t *testing.T) {
	conn, peer := newPluginTestSession(t, 763, 2)
	b := &Bot{Protocol: 763, conn: conn}
	// 首包只读取长度，保持写协程忙碌。恰好占满两个队列槽后，失败的增删均不能改快照。
	if err := b.SetChannelRegistration("demo:old", true); err != nil {
		t.Fatal(err)
	}
	var header [1]byte
	if _, err := io.ReadFull(peer, header[:]); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.SendPayload("demo:fill", nil); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(b.SetChannelRegistration("demo:new", true), session.ErrQueueFull) ||
		!errors.Is(b.SetChannelRegistration("demo:old", false), session.ErrQueueFull) ||
		!b.ChannelRegistered("demo:old") || b.ChannelRegistered("demo:new") {
		t.Fatal("队列满时错误地确认了频道变更")
	}
}
