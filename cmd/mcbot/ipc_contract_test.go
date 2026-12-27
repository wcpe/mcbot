package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
)

func runIPCTranscript(t *testing.T, input string) []ipcclient.Event {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mcbot-ipc")
	if os.PathSeparator == '\\' {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 IPC 测试程序失败: %v %s", err, output)
	}
	cmd := exec.Command(bin, "-ipc")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("创建 stdin 失败: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("创建 stdout 失败: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 IPC 测试程序失败: %v", err)
	}
	if _, err := io.WriteString(stdin, input); err != nil {
		t.Fatalf("写入 IPC 输入失败: %v", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatalf("关闭 IPC 输入失败: %v", err)
	}
	data, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatalf("读取 IPC 输出失败: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("IPC 测试程序退出失败: %v，输出 %s", err, data)
	}

	var events []ipcclient.Event
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		var event ipcclient.Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatalf("IPC 输出不是 JSON: %v，行 %q", err, scanner.Text())
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("扫描 IPC 输出失败: %v", err)
	}
	return events
}

func eventNames(events []ipcclient.Event) string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.Event)
	}
	return strings.Join(names, ",")
}

func TestIPCVersionNegotiationAndLegacyCommands(t *testing.T) {
	events := runIPCTranscript(t, strings.Join([]string{
		`{"cmd":"negotiate","request_id":"hello-1","ipc_versions":[99,1]}`,
		`{"cmd":"ping","request_id":"ping-1","ipc_version":1}`,
		`{"cmd":"quit","request_id":"quit-1","ipc_version":1}`,
		"",
	}, "\n"))
	if got := eventNames(events); got != "ready,negotiated,pong,exiting" {
		t.Fatalf("协商后的事件顺序错误: %s", got)
	}
	if events[0].Transport != ipcclient.TransportName || events[0].ApplicationVersion == "" || len(events[0].SupportedIPCVersions) != 1 {
		t.Fatalf("ready 缺少稳定的协议元数据: %+v", events[0])
	}
	if events[1].RequestID != "hello-1" || events[1].IPCVersion != ipcclient.ProtocolVersion || events[1].ApplicationVersion == "" {
		t.Fatalf("协商响应未保留请求与版本作用域: %+v", events[1])
	}
	if events[2].RequestID != "ping-1" || events[3].RequestID != "quit-1" || events[3].Reason != "quit" {
		t.Fatalf("协商后的命令没有关联响应或退出原因: %+v", events[2:])
	}
}

func TestIPCLegacyPingAndQuitRemainUsable(t *testing.T) {
	events := runIPCTranscript(t, "{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n")
	if got := eventNames(events); got != "ready,pong,exiting" {
		t.Fatalf("旧命令回放失败: %s", got)
	}
	if events[1].RequestID != "" || events[2].Reason != "quit" {
		t.Fatalf("旧命令不应凭空生成请求标识: %+v", events)
	}
}

func TestIPCLegacySpawnDisconnectAndQuitRemainUsable(t *testing.T) {
	server := &testkit.MockServer{Addr: "127.0.0.1:0"}
	if err := server.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer server.Close()

	events := runIPCTranscript(t, fmt.Sprintf("{\"cmd\":\"spawn\",\"id\":\"b1\",\"addr\":%q,\"protocol\":763,\"username\":\"legacy\"}\n{\"cmd\":\"disconnect\",\"id\":\"b1\"}\n{\"cmd\":\"quit\"}\n", server.BoundAddr().String()))
	if got := eventNames(events); got != "ready,connected,disconnected,exiting" {
		t.Fatalf("旧 spawn/disconnect/quit 回放失败: %s，事件 %+v", got, events)
	}
	if events[1].GameProtocol != 763 || server.Connections() < 1 {
		t.Fatalf("旧 spawn 没有使用游戏协议号或未建立连接: %+v，连接数 %d", events[1], server.Connections())
	}
}

func TestIPCEOFEmitsExitReason(t *testing.T) {
	events := runIPCTranscript(t, "{\"cmd\":\"ping\"}\n")
	if got := eventNames(events); got != "ready,pong,exiting" || events[2].Reason != "eof" {
		t.Fatalf("EOF 收尾事件错误: %s，事件 %+v", got, events)
	}
}

func TestIPCNegotiationRejectsUnsupportedVersionAndProtectsNewFields(t *testing.T) {
	events := runIPCTranscript(t, strings.Join([]string{
		`{"cmd":"negotiate","request_id":"hello-1","ipc_versions":[99]}`,
		`{"cmd":"ping"}`,
		`{"cmd":"ping","request_id":"new-1"}`,
		`{"cmd":"quit"}`,
		"",
	}, "\n"))
	if got := eventNames(events); got != "ready,protocol_error,pong,protocol_error,exiting" {
		t.Fatalf("不兼容协商后的事件顺序错误: %s", got)
	}
	if events[1].ErrorCode != "ipc_version_unsupported" || len(events[1].SupportedIPCVersions) != 1 {
		t.Fatalf("不兼容版本没有给出可机读原因: %+v", events[1])
	}
	if events[3].ErrorCode != "ipc_negotiation_required" || events[3].RequestID != "new-1" {
		t.Fatalf("未协商的新字段未被拒绝: %+v", events[3])
	}
}

func TestIPCInvalidJSONKeepsProtocolErrorMachineReadable(t *testing.T) {
	events := runIPCTranscript(t, "{\"cmd\":\n{\"cmd\":\"quit\"}\n")
	if got := eventNames(events); got != "ready,action_error,exiting" {
		t.Fatalf("非法 JSON 的事件顺序错误: %s", got)
	}
	if events[1].ErrorCode != "invalid_json" || events[1].Error == "" {
		t.Fatalf("非法 JSON 缺少机器可读错误: %+v", events[1])
	}
}
