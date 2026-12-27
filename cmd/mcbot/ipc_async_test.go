package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

type ipcProcessFixture struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	events chan ipcclient.Event
}

func startIPCProcessFixture(t *testing.T) *ipcProcessFixture {
	t.Helper()
	bin := buildIPCTestBinary(t)
	cmd := exec.Command(bin, "-ipc")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("创建 IPC stdin 失败: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("创建 IPC stdout 失败: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 IPC 进程失败: %v", err)
	}
	fixture := &ipcProcessFixture{t: t, cmd: cmd, stdin: stdin, events: make(chan ipcclient.Event, 128)}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var event ipcclient.Event
			if json.Unmarshal(scanner.Bytes(), &event) == nil {
				fixture.events <- event
			}
		}
		close(fixture.events)
	}()
	t.Cleanup(func() {
		_ = fixture.stdin.Close()
		if fixture.cmd.Process != nil {
			_ = fixture.cmd.Process.Kill()
		}
		_ = fixture.cmd.Wait()
	})
	return fixture
}

func (f *ipcProcessFixture) send(format string, args ...any) {
	f.t.Helper()
	if _, err := fmt.Fprintf(f.stdin, format+"\n", args...); err != nil {
		f.t.Fatalf("写入 IPC 命令失败: %v", err)
	}
}

func (f *ipcProcessFixture) waitFor(predicate func(ipcclient.Event) bool, description string) ipcclient.Event {
	f.t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case event, ok := <-f.events:
			if !ok {
				f.t.Fatalf("IPC 输出提前结束，等待 %s", description)
			}
			if predicate(event) {
				return event
			}
		case <-deadline.C:
			f.t.Fatalf("等待 IPC 事件超时: %s", description)
		}
	}
}

func (f *ipcProcessFixture) negotiateAndSpawn(t *testing.T, addr string) {
	t.Helper()
	f.waitFor(func(event ipcclient.Event) bool { return event.Event == "ready" }, "ready")
	f.send(`{"cmd":"negotiate","request_id":"hello","ipc_versions":[1]}`)
	f.waitFor(func(event ipcclient.Event) bool { return event.Event == "negotiated" && event.RequestID == "hello" }, "negotiated")
	f.send(`{"cmd":"spawn","request_id":"spawn","ipc_version":1,"id":"b1","addr":%q,"game_protocol":763,"username":"async"}`, addr)
	f.waitFor(func(event ipcclient.Event) bool { return event.Event == "connected" && event.ID == "b1" }, "connected")
}

func finishIPCProcessFixture(f *ipcProcessFixture) {
	f.send(`{"cmd":"quit","request_id":"quit","ipc_version":1}`)
	_ = f.stdin.Close()
	if err := f.cmd.Wait(); err != nil {
		f.t.Fatalf("IPC 进程退出失败: %v", err)
	}
}

func TestIPCAsyncActionsCorrelateOutOfOrderAndKeepPingResponsive(t *testing.T) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatal(err)
	}
	var digPackets atomic.Int32
	server := &testkit.MockServer{
		Addr: "127.0.0.1:0",
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			id, n := binary.Uvarint(frame)
			if n <= 0 {
				return
			}
			if name, ok := reg.PacketName("play", "toServer", int32(id)); ok && name == "block_dig" {
				digPackets.Add(1)
			}
		},
	}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	fixture := startIPCProcessFixture(t)
	fixture.negotiateAndSpawn(t, server.BoundAddr().String())
	fixture.send(`{"cmd":"dig","id":"b1","request_id":"slow","ipc_version":1,"x":0,"y":64,"z":0,"face":1,"duration_ms":220,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "slow" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "slow accepted")
	fixture.send(`{"cmd":"spawn","request_id":"spawn-2","ipc_version":1,"id":"b2","addr":%q,"game_protocol":763,"username":"async-2"}`, server.BoundAddr().String())
	fixture.waitFor(func(event ipcclient.Event) bool { return event.Event == "connected" && event.ID == "b2" }, "等待动作期间连接第二个 Bot")
	fixture.send(`{"cmd":"ping","request_id":"probe","ipc_version":1}`)
	fixture.waitFor(func(event ipcclient.Event) bool { return event.Event == "pong" && event.RequestID == "probe" }, "pending action 期间的 ping")
	fixture.send(`{"cmd":"dig","id":"b1","request_id":"fast","ipc_version":1,"x":1,"y":64,"z":0,"face":1,"duration_ms":20,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "fast" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "fast accepted")

	fastDone := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "fast" && event.Terminal
	}, "fast terminal")
	if fastDone.Status != ipcclient.IPCActionStatusCompleted || fastDone.Action != "dig" || fastDone.Generation == 0 {
		t.Fatalf("fast 终态字段错误: %+v", fastDone)
	}
	slowDone := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "slow" && event.Terminal
	}, "slow terminal")
	if slowDone.Status != ipcclient.IPCActionStatusCompleted || slowDone.Action != "dig" || slowDone.Generation != fastDone.Generation {
		t.Fatalf("slow 终态字段错误: %+v", slowDone)
	}
	packetDeadline := time.NewTimer(2 * time.Second)
	defer packetDeadline.Stop()
	for digPackets.Load() < 4 {
		select {
		case <-packetDeadline.C:
			t.Fatalf("服务端观察到的挖掘包不足，说明动作没有真实写入: %d", digPackets.Load())
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	fixture.send(`{"cmd":"disconnect","id":"b2","request_id":"disconnect-2","ipc_version":1}`)
	fixture.waitFor(func(event ipcclient.Event) bool { return event.Event == "disconnected" && event.ID == "b2" }, "第二个 Bot 正常断开")
	finishIPCProcessFixture(fixture)
}

func TestIPCAsyncActionsTimeoutCancelDisconnectAndDuplicate(t *testing.T) {
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	fixture := startIPCProcessFixture(t)
	fixture.negotiateAndSpawn(t, server.BoundAddr().String())
	fixture.send(`{"cmd":"dig","id":"b1","request_id":"timeout","ipc_version":1,"x":0,"y":64,"z":0,"face":1,"duration_ms":1000,"timeout_ms":40}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "timeout" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "timeout accepted")
	timeoutEvent := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "timeout" && event.Terminal
	}, "timeout terminal")
	if timeoutEvent.Status != ipcclient.IPCActionStatusTimeout || timeoutEvent.ErrorCode != ipcActionErrorTimeout {
		t.Fatalf("超时终态错误: %+v", timeoutEvent)
	}

	fixture.send(`{"cmd":"dig","id":"b1","request_id":"failed","ipc_version":1,"x":0.5,"y":64,"z":0,"face":1,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "failed" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "failed accepted")
	failedEvent := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "failed" && event.Terminal
	}, "failed terminal")
	if failedEvent.Status != ipcclient.IPCActionStatusFailed || failedEvent.ErrorCode != "ACTION_INVALID_ARGUMENT" {
		t.Fatalf("失败终态错误: %+v", failedEvent)
	}

	fixture.send(`{"cmd":"dig","id":"b1","request_id":"cancel-me","ipc_version":1,"x":0,"y":64,"z":0,"face":1,"duration_ms":1000,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "cancel-me" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "cancel target accepted")
	fixture.send(`{"cmd":"cancel","id":"b1","request_id":"cancel-command","target_request_id":"cancel-me","ipc_version":1}`)
	cancelled := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "cancel-me" && event.Terminal
	}, "cancel target terminal")
	if cancelled.Status != ipcclient.IPCActionStatusCancelled || cancelled.ErrorCode != ipcActionErrorCancelled {
		t.Fatalf("取消终态错误: %+v", cancelled)
	}
	cancelAck := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "cancel-command" && event.Terminal
	}, "cancel command terminal")
	if cancelAck.Status != ipcclient.IPCActionStatusCompleted || cancelAck.TargetRequestID != "cancel-me" {
		t.Fatalf("取消回执错误: %+v", cancelAck)
	}

	fixture.send(`{"cmd":"dig","id":"b1","request_id":"duplicate","ipc_version":1,"x":0,"y":64,"z":0,"face":1,"duration_ms":100,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "duplicate" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "duplicate first accepted")
	fixture.send(`{"cmd":"dig","id":"b1","request_id":"duplicate","ipc_version":1,"x":1,"y":64,"z":0,"face":1,"duration_ms":100,"timeout_ms":2000}`)
	duplicateError := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == "action_error" && event.RequestID == "duplicate"
	}, "duplicate request error")
	if duplicateError.ErrorCode != ipcActionErrorDuplicateRequest {
		t.Fatalf("重复请求错误码错误: %+v", duplicateError)
	}
	duplicateDone := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "duplicate" && event.Terminal
	}, "duplicate original terminal")
	if duplicateDone.Status != ipcclient.IPCActionStatusCompleted {
		t.Fatalf("重复请求的原动作不应被影响: %+v", duplicateDone)
	}

	fixture.send(`{"cmd":"dig","id":"b1","request_id":"disconnect-me","ipc_version":1,"x":0,"y":64,"z":0,"face":1,"duration_ms":1000,"timeout_ms":2000}`)
	fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "disconnect-me" && event.Status == ipcclient.IPCActionStatusAccepted
	}, "disconnect target accepted")
	fixture.send(`{"cmd":"disconnect","id":"b1","request_id":"disconnect-command","ipc_version":1}`)
	disconnected := fixture.waitFor(func(event ipcclient.Event) bool {
		return event.Event == ipcclient.IPCActionEvent && event.RequestID == "disconnect-me" && event.Terminal
	}, "disconnect target terminal")
	if disconnected.Status != ipcclient.IPCActionStatusCancelled || disconnected.ErrorCode != ipcActionErrorConnectionEnded {
		t.Fatalf("断线终态错误: %+v", disconnected)
	}
	time.Sleep(100 * time.Millisecond)
	finishIPCProcessFixture(fixture)
}
