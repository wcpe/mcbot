package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

func newTestIPCOutput(t testing.TB, dst io.Writer) *processControl {
	t.Helper()
	ctx, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	p := &processControl{ctx: ctx, stop: cancel}
	p.ipc = newIPCOutput(p, dst)
	return p
}

func readQueued(t *testing.T, q *ipcOutput, name string) ipcEvent {
	t.Helper()
	for {
		frame := q.next()
		var ev ipcEvent
		if json.Unmarshal(frame.line, &ev) != nil {
			t.Fatalf("等待 %s 得到无效事件，长度 %d", name, len(frame.line))
		}
		if (ev.Event == "login" || ev.Event == "spawned" || ev.Event == "respawned") && ev.Event != name {
			continue
		}
		if ev.Event != name {
			t.Fatalf("等待 %s 得到 %s，长度 %d", name, ev.Event, len(frame.line))
		}
		return ev
	}
}

func TestIPCOutputCoalescing(t *testing.T) {
	p := newTestIPCOutput(t, io.Discard)
	q := p.ipc
	x := &ipcBot{b: &bot.Bot{}, process: p, generation: 1}
	c := ipcCommand{Cmd: "subscribe", ID: "a", Category: ipcclient.CategoryBlockChange, SubscriptionID: "one", RequestID: "sub"}
	p.subscription(c, x)
	for i := range 10000 {
		x.blockChanged(int32(i), 4, -1, int64(i))
	}
	p.emit(ipcEvent{Event: "action", Terminal: true, Status: "completed", ID: "a", RequestID: "done"})
	readQueued(t, q, "subscribed")
	if e := readQueued(t, q, "action"); !e.Terminal || e.RequestID != "done" {
		t.Fatal("动作终态被遥测覆盖")
	}
	e := readQueued(t, q, "telemetry")
	if e.Block == nil || e.Block.X != 9999 || e.Block.StateID != 9999 || e.Coalesced != 9999 || e.SubscriptionID != "one" {
		t.Fatalf("样本没有按订阅合并 %+v", e)
	}
	x.blockChanged(10, 0, 0, 3)
	c.Cmd, c.RequestID = "unsubscribe", "remove"
	p.subscription(c, x)
	x.blockChanged(11, 0, 0, 4)
	end := readQueued(t, q, "unsubscribed")
	stats := q.snapshot()
	if end.Coalesced != 9999 || q.next().line != nil || stats.PeakTelemetry != 1 || stats.Coalesced != 9999 || stats.Discarded != 1 ||
		q.subscriptions != 0 || x.observers.active.Load() || x.observers.byID != nil || x.observers.byCategory != nil {
		t.Fatalf("取消后仍有残留或统计错误 %+v", stats)
	}
	t.Logf("暂停读取期间 10000 个样本，峰值 %d，合并 %d，取消清除 %d", stats.PeakTelemetry, stats.Coalesced, stats.Discarded)
}

func TestIPCControlBudget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		size, count int
	}{{"frames", 32, ipcControlFrames}, {"bytes", 1 << 20, 3}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestIPCOutput(t, io.Discard)
			for i := range tc.count {
				p.emit(ipcEvent{Event: "pong", RequestID: strings.Repeat("x", tc.size) + fmt.Sprint(i)})
			}
			// 无写协程时必须显式结束，不能误把最后的动作终态当作成功交付。
			p.emit(ipcEvent{Event: "action", Terminal: true, RequestID: strings.Repeat("x", tc.size)})
			q := p.ipc
			stats := q.snapshot()
			if p.ctx.Err() == nil || p.exit().reason != "output_overflow" || !p.outputFailed.Load() ||
				stats.PeakControlFrames != tc.count || stats.PeakControlBytes > ipcControlBytes || stats.PeakControlBytes < tc.count*tc.size {
				t.Fatalf("控制队列越界或缺少失败原因 %+v", stats)
			}
			t.Logf("队列峰值 %d 帧，%d 字节", stats.PeakControlFrames, stats.PeakControlBytes)
			for i := range tc.count {
				if !strings.HasSuffix(readQueued(t, q, "pong").RequestID, fmt.Sprint(i)) {
					t.Fatal("已排队回应被覆盖或乱序")
				}
			}
			if q.bytes != 0 || len(q.control) != 0 {
				t.Fatal("队列未释放")
			}
		})
	}
}

func TestIPCOutputEncodedBoundary(t *testing.T) {
	const overhead = len(`{"event":"pong","request_id":""}`)
	for _, n := range []int{ipcclient.MaxEventBytes - 1, ipcclient.MaxEventBytes, ipcclient.MaxEventBytes + 1} {
		p := newTestIPCOutput(t, io.Discard)
		p.emit(ipcEvent{Event: "pong", RequestID: strings.Repeat("x", n-overhead)})
		line := p.ipc.next().line
		if n > ipcclient.MaxEventBytes {
			if len(line) != 0 || p.ctx.Err() == nil || p.exit().reason != "output_frame_too_large" {
				t.Fatal("超长输出没有显式失败")
			}
		} else if len(line) != n+1 || line[n] != '\n' || !json.Valid(line) {
			t.Fatalf("事件在 %d 字节处被截断", n)
		}
	}
}

// 直接使用无人读取的系统管道。标准输入只需两条命令就能产生一次大写入，
// 不依赖填满输入队列来触发保护，也不允许通过强杀得到成功退出。
func TestIPCOutputPipes(t *testing.T) {
	bin := buildIPCTestBinary(t)
	const negotiate = `{"cmd":"negotiate","ipc_versions":[1]}`
	for _, mode := range []string{"paused", "stalled", "broken"} {
		t.Run(mode, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "-ipc")
			var diag bytes.Buffer
			cmd.Stdout, cmd.Stderr = w, &diag
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			_ = w.Close()
			id := strings.Repeat("a", 512<<10)
			if _, err = fmt.Fprintf(stdin, "%s\n{\"cmd\":\"ping\",\"request_id\":%q}\n", negotiate, id); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if mode == "broken" {
				_ = r.Close()
			} else if mode == "paused" {
				if _, err = io.WriteString(stdin, "{\"cmd\":\"quit\"}\n"); err != nil {
					t.Fatal(err)
				}
				time.Sleep(100 * time.Millisecond)
				raw, err := io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				var events []ipcEvent
				for _, line := range bytes.Split(bytes.TrimSuffix(raw, []byte{'\n'}), []byte{'\n'}) {
					var ev ipcEvent
					if json.Unmarshal(line, &ev) != nil {
						t.Fatal("恢复读取后帧损坏")
					}
					events = append(events, ev)
				}
				if eventNames(events) != "ready,negotiated,pong,exiting" || events[2].RequestID != id || events[3].Queue == nil {
					t.Fatalf("恢复读取后事件错误 %s", eventNames(events))
				}
			}
			err = cmd.Wait()
			if ctx.Err() != nil || time.Since(start) > 5*time.Second {
				t.Fatal("输出阻塞时未及时收尾")
			}
			if mode == "paused" {
				if err != nil || diag.Len() != 0 {
					t.Fatalf("恢复读取后仍失败 %v", err)
				}
				return
			}
			code := "output_timeout"
			if mode == "broken" {
				code = "output_error"
			}
			if err == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(diag.String(), code) {
				t.Fatalf("输出错误归因失败 %v，诊断 %s", err, &diag)
			}
		})
	}
	t.Run("command-lines", func(t *testing.T) {
		p := startProcessProbe(t, bin, "-ipc")
		p.send(negotiate)
		const ping = `{"cmd":"ping","request_id":"边界"}`
		p.send(ping + strings.Repeat(" ", ipcclient.MaxCommandBytes-len(ping)) + "\r")
		p.send(ping + strings.Repeat(" ", ipcclient.MaxCommandBytes+1-len(ping)))
		p.wait(1, "input_error")
		events := p.events()
		if eventNames(events) != "ready,negotiated,pong,action_error,exiting" || events[2].RequestID != "边界" ||
			!events[3].Fatal || events[3].ErrorCode != "input_error" || events[3].Reason != "frame_too_large" || events[4].Reason != "input_error" {
			t.Fatalf("帧长判断没有包含空白或错误地计算了 CRLF %s", eventNames(events))
		}
	})
	t.Run("escaped-event", func(t *testing.T) {
		p := startProcessProbe(t, bin, "-ipc")
		p.send(negotiate)
		// 这是合法的短命令，但 JSON 输出对尖括号的转义会使响应超限。
		p.send(`{"cmd":"ping","request_id":"` + strings.Repeat("<", 400000) + `"}`)
		p.wait(1, "output_frame_too_large")
		if p.out.Len() > 1024 || strings.Contains(p.diag.String(), "<<") {
			t.Fatal("泄露或部分交付了超长事件")
		}
	})
}
