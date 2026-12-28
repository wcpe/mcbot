package ipcclient

import (
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func buildClientBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mcbot")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "../cmd/mcbot")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 mcbot 失败: %v %s", err, out)
	}
	return bin
}

// TestIPCClientPingPong 通过独立进程验证旧客户端的探测命令。
func TestIPCClientPingPong(t *testing.T) {
	bin := buildClientBinary(t)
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

func TestClientClose(t *testing.T) {
	bin := buildClientBinary(t)
	t.Run("concurrent", func(t *testing.T) {
		c, err := Spawn(bin)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err = c.SendCommand(Command{Cmd: "ping"}); err != nil {
			t.Fatal(err)
		}
		const n = 16
		results := make(chan error, n)
		for range n {
			go func() { results <- c.Close() }()
		}
		deadline := time.After(7 * time.Second)
		for range n {
			select {
			case err := <-results:
				if err != nil {
					t.Fatal(err)
				}
			case <-deadline:
				t.Fatal("并发关闭未收尾")
			}
		}
		var events []Event
		for ev := range c.Events() {
			events = append(events, ev)
		}
		if len(events) != 3 || events[0].Event != "ready" || events[1].Event != "pong" || events[2].Event != "exiting" || events[2].Reason != "quit" {
			t.Fatalf("关闭丢失或重复交付事件 %+v", events)
		}
		if !c.cmd.ProcessState.Success() || !errors.Is(c.SendCommand(Command{Cmd: "ping"}), io.ErrClosedPipe) {
			t.Fatal("关闭后仍能发送，或子进程未正常回收")
		}
	})
	t.Run("unread", func(t *testing.T) {
		c, err := Spawn(bin)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for i := 0; i < cap(c.events)+8; i++ {
			if err = c.SendCommand(Command{Cmd: "ping"}); err != nil {
				t.Fatal(err)
			}
		}
		if err = c.Close(); err == nil || c.Close() != err || !c.cmd.ProcessState.Success() || len(c.events) != cap(c.events) {
			t.Fatal("事件无人读取时必须回收进程并明确报告未交付事件")
		}
	})
}
