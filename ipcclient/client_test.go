package ipcclient

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestIPCClientPingPong IPC 客户端骨架回归：ping→pong 事件链路。
// 需要 mcbot 二进制——构建后放置于临时路径驱动。
func TestIPCClientPingPong(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "mcbot")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "../cmd/mcbot")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 mcbot 失败: %v %s", err, out)
	}
	c, err := Spawn(bin)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	defer c.Close()
	if err := c.Send(map[string]any{"cmd": "ping"}); err != nil {
		t.Fatalf("ping 发送失败: %v", err)
	}
	deadline := time.After(3 * time.Second)
	gotReady, gotPong := false, false
	for !(gotReady && gotPong) {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatalf("事件流提前关闭 ready=%v pong=%v", gotReady, gotPong)
			}
			if ev.Event == "ready" {
				gotReady = true
			}
			if ev.Event == "pong" {
				gotPong = true
			}
		case <-deadline:
			t.Fatalf("超时 ready=%v pong=%v", gotReady, gotPong)
		}
	}
}
