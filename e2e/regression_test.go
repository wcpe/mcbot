// e2e 全流程回归：mock 服务器 + bot 全生命周期。
// 测试基建哲学——mcproto testkit 假服务器为对端，bot 库内驱动，
// 全链路不依赖外部服务器，任何机器可复跑。
package e2e

import (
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

// TestModsimForgeRegression mod 握手回归：
// forge 画像 bot 对 FML3 mock 服——握手应答被服务端验证接受。
func TestModsimForgeRegression(t *testing.T) {
	validated := make(chan bool, 1)
	srv := &testkit.MockServer{
		Addr:  "127.0.0.1:0",
		Forge: true,
		OnForgeValidation: func(conn net.Conn, ok bool, detail string) {
			t.Logf("Forge 验证: pass=%v detail=%s", ok, detail)
			validated <- ok
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer srv.Close()

	shared := version.NewRegistry()
	b := &bot.Bot{
		Username:  "e2emod",
		Protocol:  763,
		SharedReg: shared,
	}
	b.ModProfile(modproto.SimProfile{
		Loader: modproto.LoaderForge,
		Mods:   []modproto.ModDefinition{{ID: "examplemod", Version: "1.0.0"}},
	})
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	go b.Run()
	defer b.Close()

	select {
	case ok := <-validated:
		if !ok {
			t.Fatal("Forge 登录握手验证失败")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Forge 登录握手验证超时")
	}
}
