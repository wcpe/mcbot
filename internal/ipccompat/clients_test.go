//go:build ipccompat

package ipccompat

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wcpe/mcbot/ipcclient"
)

func runGo(t *testing.T, path, address string, steps []step, advance func(step)) {
	t.Helper()
	c, err := ipcclient.Spawn(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Errorf("Go 控制端回收进程: %v", err)
		}
	}()
	deadline := time.After(15 * time.Second)
	for i, s := range steps {
		for _, cmd := range s.Send {
			if cmd.Cmd == "spawn" {
				cmd.Addr = address
			}
			if err := c.SendCommand(cmd); err != nil {
				t.Fatalf("第 %d 步发送 %s: %v", i+1, cmd.Cmd, err)
			}
		}
		advance(s)
		var events []ipcclient.Event
		for range s.Want {
			select {
			case ev, ok := <-c.Events():
				if !ok {
					t.Fatalf("第 %d 步意外 EOF", i+1)
				}
				events = append(events, ev)
			case <-deadline:
				t.Fatalf("第 %d 步等待事件超时，已收到 %d 帧", i+1, len(events))
			}
		}
		assertStep(t, i, s, events)
	}
	select {
	case _, ok := <-c.Events():
		if ok {
			t.Fatal("退出后仍收到事件")
		}
	case <-deadline:
		t.Fatal("等待 EOF 超时")
	}
}

// 直接按行验证子进程输出，防止 Go 结构体解码把缺失的必填字段补成零值。
func runStream(t *testing.T, path, client, address, file string, steps []step, advance func(step), bundle contract) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-ipc")
	if client == "Node" {
		cmd = exec.CommandContext(ctx, "node", "testdata/client.mjs", path, address, file)
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = input.Close()
			cancel()
			_ = cmd.Wait()
		}
	}()
	scanner := ipcclient.NewEventScanner(output)
	encoder := json.NewEncoder(input)
	for i, s := range steps {
		if client == "Node" {
			if _, err = io.WriteString(input, "\n"); err != nil {
				t.Fatal(err)
			}
		} else {
			for _, c := range s.Send {
				if c.Cmd == "spawn" {
					c.Addr = address
				}
				if err = encoder.Encode(c); err != nil {
					t.Fatal(err)
				}
			}
			if s.EOF {
				if err = input.Close(); err != nil {
					t.Fatal(err)
				}
			}
		}
		advance(s)
		var events []ipcclient.Event
		for range s.Want {
			if !scanner.Scan() {
				t.Fatalf("第 %d 步意外 EOF，已读 %d 帧，错误 %v", i+1, len(events), scanner.Err())
			}
			events = append(events, bundle.event(t, scanner.Bytes()))
		}
		assertStep(t, i, s, events)
	}
	_ = input.Close()
	if scanner.Scan() || scanner.Err() != nil {
		t.Fatalf("退出后仍有输出或读管道失败: %v", scanner.Err())
	}
	if err = cmd.Wait(); err != nil || stderr.Len() != 0 {
		t.Fatalf("子进程收尾失败 %v，stderr %d 字节", err, stderr.Len())
	}
}

// 畸形输入和未经 JSON 转义的边界帧需要直接写管道，不能通过类型化客户端构造。
func runPipe(t *testing.T, path, client, input, diagnostic string, bundle contract) []ipcclient.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-ipc")
	if client == "Node" {
		cmd = exec.CommandContext(ctx, "node", "testdata/client.mjs", path)
	}
	var out, stderr bytes.Buffer
	cmd.Stdin = strings.NewReader(input)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatalf("%s 控制端无法启动，请检查可执行文件", client)
	}
	// 脚本异常的原始 stderr 可能包含本机路径或输入片段，只报告退出状态和输出量。
	code := cmd.ProcessState.ExitCode()
	if diagnostic == "" {
		if err != nil || stderr.Len() != 0 {
			t.Fatalf("管道执行失败，退出码 %d，已读 %d 行，stderr %d 字节，超时 %t",
				code, bytes.Count(out.Bytes(), []byte{'\n'}), stderr.Len(), ctx.Err() != nil)
		}
	} else if code != 1 ||
		!strings.HasPrefix(stderr.String(), diagnostic+" ") || stderr.Len() > 1024 || out.Len() > 1024 {
		t.Fatalf("未正确隔离 %s，退出码 %d，stdout %d 字节，stderr %d 字节", diagnostic, code, out.Len(), stderr.Len())
	}
	var events []ipcclient.Event
	for out.Len() > 0 {
		line, err := out.ReadBytes('\n')
		if err != nil || !utf8.Valid(line) {
			t.Fatalf("stdout 第 %d 行不是完整的 UTF-8 事件", len(events)+1)
		}
		events = append(events, bundle.event(t, line[:len(line)-1]))
	}
	return events
}

func testFraming(t *testing.T, path, client string, bundle contract) {
	// 字节上限在修剪行首尾空白之前判定。保留多字节请求标识，不能按字符个数截断。
	const ping = `{"cmd":"ping","request_id":"探活","future_option":true}`
	const start = "{\"cmd\":\"negotiate\",\"ipc_versions\":[1]}\n"
	full := ping + strings.Repeat(" ", ipcclient.MaxCommandBytes-len(ping))
	input := start + full + "\r\n" + `{"cmd":"ping","request_id":"类型","slot":"3"}` + "\n{\"cmd\":\"ping\",\"id\":\"\xff\"}\n" + full + "\n"
	events := runPipe(t, path, client, input, "", bundle)
	if len(events) != 7 || events[0].Event != "ready" || events[1].Event != "negotiated" ||
		events[2].Event != "pong" || events[2].RequestID != "探活" || events[3].RequestID != "类型" ||
		events[3].ErrorCode != "invalid_json" || events[4].ErrorCode != "invalid_json" ||
		events[5].Event != "pong" || events[5].RequestID != "探活" || events[6].Reason != "eof" {
		t.Fatal("临界长度、坏字段类型或 UTF-8 错误恢复不符")
	}
	events = runPipe(t, path, client, full+" \r\n", "input_error frame_too_large", bundle)
	if len(events) != 3 || events[0].Event != "ready" || events[1].Event != "action_error" || events[1].ErrorCode != "input_error" ||
		events[1].Reason != "frame_too_large" || !events[1].Fatal || events[2].Event != "exiting" || events[2].Reason != "input_error" || !events[2].Fatal {
		t.Fatal("超过命令上限一个字节时未按致命输入错误退出")
	}
}
