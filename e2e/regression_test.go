// e2e 全流程回归：mock 服务器 + bot 全生命周期。
// 测试基建哲学——mcproto testkit 假服务器为对端，bot 库内驱动，
// 全链路不依赖外部服务器，任何机器可复跑。
package e2e

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

// TestFullLifecycleRegression 全流程回归：
// 起 mock 服→bot 登录→进 play→移动→聊天→断开，逐环节断言。
func TestFullLifecycleRegression(t *testing.T) {
	srv := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := srv.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer srv.Close()

	shared := version.NewRegistry()
	b := &bot.Bot{
		Username:  "e2ebot",
		Protocol:  763,
		SharedReg: shared,
	}
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()

	// 在线后动作链：移动/聊天/挖掘——全链路无错误即行为层契约保持
	time.Sleep(300 * time.Millisecond)
	if err := b.SendPosition(1.0, 64.0, 1.0); err != nil {
		t.Errorf("移动发包失败: %v", err)
	}
	if err := b.Chat("e2e regression"); err != nil {
		t.Errorf("聊天失败: %v", err)
	}
	if err := b.SwingArm(); err != nil {
		t.Errorf("挥臂失败: %v", err)
	}
	if err := b.SendPayload("test:channel", []byte{1, 2}); err != nil {
		t.Errorf("自定义负载上行失败: %v", err)
	}

	b.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Errorf("bot 未在超时内退出")
	}
	if got := srv.Connections(); got < 1 {
		t.Errorf("mock 服务器连接计数异常: %d", got)
	}
}

// TestVanillaConfiguration 检查原版客户端无画像时的阶段边界。
// 1.21.1 的登录与配置确认共用包号；配置阶段只能看到客户端设置和第二次确认。
func TestVanillaConfiguration(t *testing.T) {
	config := make(chan []byte, 3)
	play := make(chan []byte, 1)
	srv := &testkit.MockServer{
		Addr: "127.0.0.1:0", Configuration: true,
		OnConfigurationFrame: func(_ net.Conn, frame []byte) {
			select {
			case config <- bytes.Clone(frame):
			default:
			}
		},
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			select {
			case play <- bytes.Clone(frame):
			default:
			}
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := &bot.Bot{Username: "vanillabot", Protocol: 767}
	if err := b.ConnectContext(ctx, srv.BoundAddr().String()); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.SendPayload("test:sync", []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-play:
		if !bytes.Equal(got, []byte("\x12\x09test:sync\x01\x02")) {
			t.Fatalf("进入 play 后的首包不符：%x", got)
		}
	case <-ctx.Done():
		t.Fatal("服务端没有收到 play 消息")
	}
	if len(config) != 2 {
		t.Fatalf("应只收到客户端设置与配置确认，实际收到 %d 帧", len(config))
	}
	if settings, finish := <-config, <-config; len(settings) < 2 || settings[0] != 0 || !bytes.Equal(finish, []byte{3}) {
		t.Fatalf("配置阶段帧错误：%x, %x", settings, finish)
	}
}

// TestModsimForgeRegression mod 握手回归：
// forge 画像 bot 对 FML3 mock 服——握手应答被服务端验证接受。
func TestModsimForgeRegression(t *testing.T) {
	p := connectProfile(t, 763, modproto.LoaderForge)
	// 独立构造四段式 S2CModList，wrapper 中是字节长度，不是消息编号。
	query := []byte("\x01\x01\x09minecraft\x01\x09test:sync\x013\x00\x00")
	wrapper := appendVarint([]byte("\x07\x10fml:loginwrapper\x0dfml:handshake"), len(query))
	p.send(4, append(wrapper, query...))
	reply := p.read(2)
	if !bytes.HasPrefix(reply, []byte{7, 1}) {
		t.Fatalf("未正确应答登录请求 7：%x", reply)
	}
	w, err := modproto.ParseForgeWrapper(reply[2:])
	if err != nil || w.Channel != "fml:handshake" || len(w.Body) < 2 || w.Body[0] != 2 {
		t.Fatalf("握手应答格式错误：%x, %v", reply, err)
	}
	list, err := modproto.ParseForgeModListReply(w.Body[1:])
	if err != nil || len(list.Mods) != 1 || list.Mods[0] != "examplemod" || list.Channels["test:sync"] != "3" {
		t.Fatalf("客户端未上报画像中的模组或服务端通道版本：%+v, %v", list, err)
	}
	p.send(2, append(make([]byte, 16), "\x0aprofilebot\x00"...))
	nonce := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	p.send(0x23, nonce)
	if !bytes.Equal(p.read(0x12), nonce) {
		t.Fatal("Forge 握手后心跳不符")
	}
}

// TestForgePlayAcknowledgement 用独立对端区分旧版的静默消费和实际的 FML3 确认。
func TestForgePlayAcknowledgement(t *testing.T) {
	p := connectProfile(t, 763, modproto.LoaderForge)
	p.send(2, append(make([]byte, 16), "\x0aprofilebot\x00"...))
	const channel = "\x0dfml:handshake"
	for _, id := range []byte{3, 4} { // 注册表与配置消息分别要求一次确认。
		p.send(0x17, append([]byte(channel), id))
		if got := p.read(0x0d); !bytes.Equal(got, []byte(channel+"\x63")) {
			t.Fatalf("消息 %d 未收到 FML3 确认 99：%x", id, got)
		}
	}
	// 模组数据不要求确认。用随后的心跳作为边界，避免靠等待超时判断缺包。
	p.send(0x17, []byte(channel+"\x05"))
	nonce := []byte{1, 3, 5, 7, 2, 4, 6, 8}
	p.send(0x23, nonce)
	if !bytes.Equal(p.read(0x12), nonce) {
		t.Fatal("模组数据后的心跳不符")
	}
}
