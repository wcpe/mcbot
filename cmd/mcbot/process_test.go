package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

const privateProbe = "private-process-marker"

type processProbe struct {
	t         *testing.T
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	out, diag bytes.Buffer
}

func startProcessProbe(t *testing.T, bin string, args ...string) *processProbe {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	p := &processProbe{t: t, cmd: exec.CommandContext(ctx, bin, args...)}
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.diag
	var err error
	p.stdin, err = p.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p.cmd.ProcessState == nil {
			_ = p.cmd.Process.Kill()
			_ = p.cmd.Wait()
		}
	})
	return p
}

func (p *processProbe) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *processProbe) wait(code int, diagnostic string) {
	p.t.Helper()
	start := time.Now()
	err := p.cmd.Wait()
	if elapsed := time.Since(start); elapsed >= 5*time.Second || p.cmd.ProcessState.ExitCode() != code || (err == nil) != (code == 0) {
		p.t.Fatalf("进程退出 %v，期望 %d，耗时 %v", err, code, elapsed)
	}
	if strings.Contains(p.out.String(), privateProbe) || strings.Contains(p.diag.String(), privateProbe) {
		p.t.Fatal("进程输出回显了私有输入")
	}
	if diagnostic != "" && !strings.Contains(p.diag.String(), diagnostic) || diagnostic == "" && p.diag.Len() != 0 {
		p.t.Fatalf("标准错误不符合预期，期望分类 %q，收到 %d 字节", diagnostic, p.diag.Len())
	}
}

func (p *processProbe) events() []ipcEvent {
	p.t.Helper()
	raw := p.out.Bytes()
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		p.t.Fatal("末行未完整交付")
	}
	var events []ipcEvent
	for _, line := range bytes.Split(raw[:len(raw)-1], []byte{'\n'}) {
		var ev ipcEvent
		if json.Unmarshal(line, &ev) != nil || ev.Event == "" {
			p.t.Fatal("标准输出混入了非协议内容")
		}
		events = append(events, ev)
	}
	return events
}

// 必须等对端实际读到握手和登录帧，避免只验证进程在拨号前就退出。
func blockedLogin(t *testing.T, bin string, cli bool) (*processProbe, net.Conn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var p *processProbe
	if cli {
		p = startProcessProbe(t, bin, "-addr", ln.Addr().String(), "-jitter=false")
	} else {
		p = startProcessProbe(t, bin, "-ipc")
		p.send(`{"cmd":"negotiate","ipc_versions":[1]}`)
		p.send(fmt.Sprintf(`{"cmd":"spawn","id":"a","request_id":"login","username":"probe","addr":%q}`, ln.Addr().String()))
	}
	deadline := time.Now().Add(8 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	for i := 0; i < 2; i++ {
		n, err := binary.ReadUvarint(r)
		if err != nil || n < 2 || n > 512 {
			t.Fatalf("登录数据长度错误 %d %v", n, err)
		}
		if _, err = io.CopyN(io.Discard, r, int64(n)); err != nil {
			t.Fatal(err)
		}
	}
	return p, conn
}

func TestProcessExitContract(t *testing.T) {
	bin := buildIPCTestBinary(t)
	t.Run("CLI", func(t *testing.T) {
		for _, args := range [][]string{{"-addr"}, {"-count", privateProbe}, {"-modsim", privateProbe}, {"--worker-epoch-generation=" + privateProbe}, {privateProbe}} {
			p := startProcessProbe(t, bin, args...)
			p.wait(2, "CLI_INVALID_ARGUMENT")
			if p.out.Len() != 0 {
				t.Fatal("参数错误写入了 stdout")
			}
		}
		p := startProcessProbe(t, bin, "--grpc-socket="+t.TempDir()+"/"+privateProbe+"/worker.sock")
		p.wait(1, "WORKER_LISTEN_FAILED")
		p, peer := blockedLogin(t, bin, true)
		// 协议 763 登录拒绝，拒绝原因由服务端提供，不可直接转交父进程。
		reason := []byte(`"` + privateProbe + `"`)
		if _, err := peer.Write(append([]byte{byte(len(reason) + 2), 0, byte(len(reason))}, reason...)); err != nil {
			t.Fatal(err)
		}
		p.wait(1, "CONNECT_FAILED")
		p, peer = blockedLogin(t, bin, true)
		// 协议 763 登录成功后由对端立即关闭，两种失败均返回 1，但诊断必须区分阶段。
		success := append([]byte{24, 2}, make([]byte, 16)...)
		success = append(success, 5, 'p', 'r', 'o', 'b', 'e', 0)
		if _, err := peer.Write(success); err != nil {
			t.Fatal(err)
		}
		_ = peer.Close()
		p.wait(1, "CONNECT_ENDED")
	})
	t.Run("recoverable", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		direct := startProcessProbe(t, bin, "-jitter=false", "-addr", addr)
		direct.wait(1, "CONNECT_FAILED")
		p := startProcessProbe(t, bin, "-ipc")
		p.send(`{"cmd":"negotiate","ipc_versions":[1]}`)
		p.send(`{"cmd":"spawn","id":"a","request_id":"bad","username":"probe","addr":"` + privateProbe + `"}`)
		p.send(fmt.Sprintf(`{"cmd":"spawn","id":"a","request_id":"dial","username":"probe","addr":%q}`, addr))
		p.send(`{"cmd":"move","slot":"` + privateProbe + `","request_id":"type","id":"a"}`)
		p.send(`{"cmd":"move","id":"a","request_id":"move"}`)
		p.send(`{"cmd":"` + privateProbe + `","id":"a","request_id":"unknown"}`)
		p.send(`{"cmd":"quit","ipc_version":99,"request_id":"wrong"}`)
		p.send(`{"cmd":"ping","request_id":"alive"}`)
		p.send(`{"cmd":"quit","request_id":"quit"}`)
		p.wait(0, "")
		events := p.events()
		if got := eventNames(events); got != "ready,negotiated,connect_failed,connect_failed,action_error,action_error,action_error,protocol_error,pong,exiting" {
			t.Fatal(got)
		}
		for i, want := range []struct {
			id, code string
			retry    bool
		}{
			{"bad", "INVALID_CONFIG", false}, {"dial", "CONNECT_FAILED", true}, {"type", "invalid_json", false},
			{"move", "ACTION_NOT_CONNECTED", true}, {"unknown", "ACTION_UNSUPPORTED", false}, {"wrong", "ipc_version_mismatch", false},
		} {
			ev := events[i+2]
			if ev.RequestID != want.id || ev.ErrorCode != want.code || ev.Error == "" || ev.Fatal || ev.Retryable != want.retry {
				t.Fatalf("第 %d 项无法按请求归因 %+v", i, ev)
			}
		}
		if events[8].RequestID != "alive" || events[9].RequestID != "quit" {
			t.Fatal("探测或退出请求关联丢失")
		}
	})
	t.Run("input-error", func(t *testing.T) {
		p := startProcessProbe(t, bin, "-ipc")
		// 约定上限只计 JSON 字节，行尾不再占用配额。
		p.send(strings.Repeat("x", (1<<20)+1))
		p.wait(1, "input_error")
		events := p.events()
		if eventNames(events) != "ready,action_error,exiting" || !events[1].Fatal || events[1].ErrorCode != "input_error" || events[2].Reason != "input_error" || !events[2].Fatal {
			t.Fatalf("致命输入错误没有正确结束进程 %+v", events)
		}
	})
	t.Run("output-error", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		defer w.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-ipc")
		var diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = w, &diag
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer input.Close()
		if err = cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(diag.String(), "output_error") {
			t.Fatalf("输出管道断开后未报告失败 %v，诊断 %s", err, diag.String())
		}
	})
	t.Run("worker-blocked-output", func(t *testing.T) {
		// 第一条回复填满输出管道，第二条命令在等待移交。即便父进程不读回复，
		// 子进程也必须在关闭输入后退出，不能一直等到外部强杀。
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--worker-epoch-generation=7")
		first := fmt.Sprintf(`{"cmd":"get-fleet-snapshot","requestId":%q}`, strings.Repeat("x", 1<<20))
		cmd.Stdin = strings.NewReader(first + "\n" + `{"cmd":"get-fleet-snapshot"}` + "\n")
		var diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = w, &diag
		if err := cmd.Run(); err == nil || ctx.Err() != nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(diag.String(), "shutdown_timeout") {
			t.Fatalf("Worker 双向阻塞后未按时回收 %v，诊断长度 %d", err, diag.Len())
		}
	})
	t.Run("worker", func(t *testing.T) {
		p := startProcessProbe(t, bin, "--worker-epoch-generation=7")
		p.send(`{"cmd":"` + privateProbe + `","requestId":"unsupported"}`)
		p.send(`{"cmd":"create-bots","requestId":"invalid","bots":"` + privateProbe + `"}`)
		p.send(`{"cmd":"send-command","botId":"none","requestId":"send","command":"` + privateProbe + `"}`)
		p.send(`{"cmd":"set-behavior","botId":"none","requestId":"behavior","behavior":"` + privateProbe + `"}`)
		p.send(`{"cmd":"get-fleet-snapshot","requestId":"alive"}`)
		_ = p.stdin.Close()
		p.wait(0, "")
		var seen []string
		dec := json.NewDecoder(&p.out)
		for {
			var ev struct {
				Event     string `json:"evt"`
				RequestID string `json:"requestId"`
				Code      string `json:"errorCode"`
			}
			if err := dec.Decode(&ev); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			if ev.Event != "heartbeat" && ev.Event != "bot-state" {
				seen = append(seen, ev.Event+"/"+ev.RequestID+"/"+ev.Code)
			}
		}
		want := []string{
			"worker-ready//", "bot-error/unsupported/ACTION_UNSUPPORTED", "bot-error/invalid/invalid_json",
			"bot-error/send/ACTION_NOT_CONNECTED", "bot-error/behavior/ACTION_INVALID_ARGUMENT", "fleet-snapshot-result/alive/",
		}
		if strings.Join(seen, ",") != strings.Join(want, ",") {
			t.Fatal(seen)
		}
		p = startProcessProbe(t, bin, "--worker-epoch-generation=7")
		p.send(strings.Repeat("x", 8<<20))
		p.wait(1, "input_error")
	})
	for _, reason := range []string{"quit", "eof"} {
		t.Run("pending-login-"+reason, func(t *testing.T) {
			p, peer := blockedLogin(t, bin, false)
			// 卡住登录后再连写一批命令，末尾的退出请求必须仍可被读取。
			const probes = 12
			for i := range probes {
				p.send(fmt.Sprintf(`{"cmd":"ping","request_id":"ping-%d"}`, i))
			}
			p.send(`{"cmd":"move","id":"a","request_id":"not-started"}`)
			if reason == "quit" {
				p.send(`{"cmd":"quit","request_id":"quit"}`)
			} else {
				_ = p.stdin.Close()
			}
			p.wait(0, "")
			events := p.events()
			if eventNames(events) != "ready,negotiated,connect_failed,"+strings.Repeat("pong,", probes)+"action_error,exiting" ||
				events[2].RequestID != "login" || events[2].ErrorCode != "CONNECT_CANCELLED" || events[len(events)-1].Reason != reason {
				t.Fatalf("阻塞登录没有正常收尾 %+v", events)
			}
			for i := range probes {
				if events[i+3].RequestID != fmt.Sprintf("ping-%d", i) {
					t.Fatal("批量命令的应答顺序或关联丢失")
				}
			}
			if ev := events[len(events)-2]; ev.RequestID != "not-started" || ev.ErrorCode != "COMMAND_CANCELLED" || ev.Fatal {
				t.Fatalf("尚未执行的命令没有明确结果 %+v", ev)
			}
			if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("连接未正常关闭 %v", err)
			}
		})
	}
	t.Run("stalled-input", func(t *testing.T) {
		p, peer := blockedLogin(t, bin, false)
		for range ipcReadAhead {
			p.send(`{"cmd":"ping"}`)
		}
		p.send(`{"cmd":"move","id":"a","request_id":"overflow"}`)
		p.send(`{"cmd":"ping","request_id":"another"}`)
		_ = p.stdin.Close()
		p.wait(0, "")
		events := p.events()
		if eventNames(events) != "ready,negotiated,action_error,action_error,connect_failed,"+strings.Repeat("pong,", ipcReadAhead)+"exiting" {
			t.Fatalf("队列阻塞时未按序结束 %s", eventNames(events))
		}
		for i, id := range []string{"overflow", "another"} {
			ev := events[i+2]
			if ev.Fatal || !ev.Retryable || ev.RequestID != id || ev.ErrorCode != "ipc_busy" {
				t.Fatalf("未入队的请求没有独立拒绝原因 %+v", ev)
			}
		}
		if end := events[len(events)-1]; end.Fatal || end.Reason != "eof" || end.RequestID != "" {
			t.Fatalf("队列阻塞时未正常处理 EOF %+v", end)
		}
		if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("队列阻塞后未关闭连接 %v", err)
		}
	})
	for _, reason := range []string{"quit", "eof", "race"} {
		t.Run("action-"+reason, func(t *testing.T) { checkActionShutdown(t, bin, reason) })
	}
}

func checkActionShutdown(t *testing.T, bin, reason string) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan net.Conn, 1)
	switched := make(chan struct{}, 1)
	server := &testkit.MockServer{Addr: "127.0.0.1:0", OnServerboundFrame: func(c net.Conn, pkt []byte) {
		id, n := binary.Uvarint(pkt)
		if n <= 0 {
			return
		}
		name, _ := reg.PacketName("play", "toServer", int32(id))
		if name == "block_dig" {
			select {
			case started <- c:
			default:
			}
		}
		if name == "held_item_slot" && bytes.Equal(pkt[n:], []byte{0, 4}) {
			select {
			case switched <- struct{}{}:
			default:
			}
		}
	}}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p := startProcessProbe(t, bin, "-ipc")
	p.send(`{"cmd":"negotiate","ipc_versions":[1]}`)
	for _, id := range []string{"a", "b"} {
		p.send(fmt.Sprintf(`{"cmd":"spawn","request_id":"start-%s","id":"%s","username":"probe%s","addr":%q}`, id, id, id, server.BoundAddr().String()))
	}
	p.send(fmt.Sprintf(`{"cmd":"spawn","request_id":"duplicate","id":"a","username":"probe","addr":%q}`, server.BoundAddr().String()))
	p.send(`{"cmd":"switch_item","slot":10,"id":"a"}`)
	p.send(`{"cmd":"dig","id":"a","request_id":"pending","x":0,"y":64,"z":0,"face":1,"duration_ms":60000,"timeout_ms":60000}`)
	p.send(`{"cmd":"switch_item","slot":4,"id":"b","request_id":"good"}`)
	var peer net.Conn
	select {
	case peer = <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("未读到挖掘开始帧")
	}
	select {
	case <-switched:
	case <-time.After(8 * time.Second):
		t.Fatal("另一连接的切槽未到达服务端")
	}
	if reason == "race" {
		go peer.Close()
	}
	if reason != "eof" {
		p.send(`{"cmd":"quit","request_id":"stop"}`)
	}
	_ = p.stdin.Close()
	p.wait(0, "")
	events := p.events()
	last := events[len(events)-1]
	if last.Event != "exiting" || (reason == "eof" && last.Reason != "eof") || (reason != "eof" && (last.Reason != "quit" || last.RequestID != "stop")) {
		t.Fatalf("退出事件不是最后一行 %+v", last)
	}
	var duplicate, rejected, accepted, cancelled, ended, completed, exiting int
	for _, ev := range events {
		switch ev.Event {
		case "connect_failed":
			if ev.RequestID == "duplicate" && ev.ErrorCode == "DUPLICATE_ID" && !ev.Retryable && !ev.Fatal {
				duplicate++
			}
		case "action_error":
			if ev.ID == "a" && ev.ErrorCode == "ACTION_INVALID_ARGUMENT" {
				rejected++
			}
		case "action":
			if ev.RequestID == "pending" {
				if ev.Terminal {
					if accepted != 1 || ev.Status != "cancelled" || ev.ErrorCode != "ACTION_CONNECTION_ENDED" {
						t.Fatalf("动作终态错误 %+v", ev)
					}
					cancelled++
				} else if ev.Status == "accepted" {
					accepted++
				}
			}
			if ev.RequestID == "good" && ev.Terminal && ev.Status == "completed" {
				completed++
			}
		case "disconnected":
			if ev.ID == "a" && cancelled != 1 {
				t.Fatal("断线通知早于动作终态")
			}
			ended++
		case "exiting":
			exiting++
		}
	}
	if duplicate != 1 || rejected != 1 || accepted != 1 || cancelled != 1 || ended != 2 || completed != 1 || exiting != 1 {
		t.Fatalf("动作或退出事件不完整 %+v", events)
	}
}
