//go:build ipccompat

package ipccompat

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wcpe/mcbot/ipcclient"
)

func runGo(t *testing.T, path, address string, steps []step) []ipcclient.Event {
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
	var events []ipcclient.Event
	for i, s := range steps {
		for _, cmd := range s.Send {
			if cmd.Cmd == "spawn" {
				cmd.Addr = address
			}
			if err := c.SendCommand(cmd); err != nil {
				t.Fatalf("第 %d 步发送 %s: %v", i+1, cmd.Cmd, err)
			}
		}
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
	}
	select {
	case _, ok := <-c.Events():
		if ok {
			t.Fatal("退出后仍收到事件")
		}
	case <-deadline:
		t.Fatal("等待 EOF 超时")
	}
	return events
}

// 畸形输入和未经 JSON 转义的边界帧需要直接写管道，不能通过类型化客户端构造。
func runPipe(t *testing.T, path, client, address, input, diagnostic string) []ipcclient.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-ipc")
	if client == "Node" {
		cmd = exec.CommandContext(ctx, "node", "testdata/client.mjs", path, address)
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
		var ev ipcclient.Event
		if err != nil || !utf8.Valid(line) || json.Unmarshal(line, &ev) != nil || ev.Event == "" {
			t.Fatalf("stdout 第 %d 行不是完整的 UTF-8 事件", len(events)+1)
		}
		events = append(events, ev)
	}
	return events
}
