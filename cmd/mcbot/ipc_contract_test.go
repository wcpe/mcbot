package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/internal/testcli"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

func runIPCTranscript(t *testing.T, input string) []ipcclient.Event {
	t.Helper()
	bin := buildIPCTestBinary(t)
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
	scanner := ipcclient.NewEventScanner(strings.NewReader(string(data)))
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

func TestMain(m *testing.M) { testcli.Main(m) }

func buildIPCTestBinary(t *testing.T) string { t.Helper(); return testcli.Path(t) }

func eventNames(events []ipcclient.Event) string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.Event)
	}
	return strings.Join(names, ",")
}

func TestIPCCompatibilityExample(t *testing.T) {
	input, err := os.ReadFile("testdata/ipc-compat.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	events := runIPCTranscript(t, string(input))
	if got := eventNames(events); got != "ready,pong,protocol_error,pong,negotiated,action_error,pong,exiting" {
		t.Fatalf("兼容样例的事件顺序不符: %s", got)
	}
	if events[1].RequestID != "" || events[2].ErrorCode != "ipc_version_unsupported" ||
		events[2].RequestID != "version-99" || events[3].RequestID != "" ||
		events[4].IPCVersion != 1 || events[4].RequestID != "version-1" {
		t.Fatalf("版本不兼容后未保留旧命令或无法重新协商: %+v", events[1:5])
	}
	if events[5].ErrorCode != "ACTION_UNSUPPORTED" || events[5].ID != "b1" ||
		events[5].RequestID != "unknown" || events[6].RequestID != "探活-1" ||
		events[7].Reason != "quit" || events[7].RequestID != "stop" {
		t.Fatalf("未知动作、可选字段或退出事件不符: %+v", events[5:])
	}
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

func TestIPCAsyncFieldsRequireNegotiation(t *testing.T) {
	events := runIPCTranscript(t, strings.Join([]string{
		`{"cmd":"ping","timeout_ms":1}`,
		`{"cmd":"ping","duration_ms":1}`,
		`{"cmd":"cancel","target_request_id":"old"}`,
		`{"cmd":"quit"}`,
		"",
	}, "\n"))
	if got := eventNames(events); got != "ready,protocol_error,protocol_error,protocol_error,exiting" {
		t.Fatalf("未协商异步字段的事件顺序错误: %s", got)
	}
	for i := 1; i <= 3; i++ {
		if events[i].ErrorCode != "ipc_negotiation_required" {
			t.Fatalf("第 %d 个异步字段未拒绝: %+v", i, events[i])
		}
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

func TestIPCInvalidActionsUseSharedErrorsAndWriteNoActionPacket(t *testing.T) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatalf("装载协议失败: %v", err)
	}
	firstAction := make(chan string, 1)
	server := &testkit.MockServer{
		Addr: "127.0.0.1:0",
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			id, n := binary.Uvarint(frame)
			if n <= 0 {
				return
			}
			name, ok := reg.PacketName("play", "toServer", int32(id))
			if ok && (name == "held_item_slot" || name == "block_dig" || name == "use_item") {
				select {
				case firstAction <- name:
				default:
				}
			}
		},
	}
	if err := server.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer server.Close()

	client, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SpawnBot("b1", server.BoundAddr().String(), "contract", 763); err != nil {
		t.Fatal(err)
	}
	// 旧模式同步处理同一连接的动作。先等对端收到合法帧，避免 quit 丢弃待写包而误判。
	for _, cmd := range []ipcclient.Command{
		{Cmd: "switch_item", ID: "b1", Slot: 9},
		{Cmd: "dig", ID: "b1", X: 0.5, Y: 64, Face: 1},
		{Cmd: "move_to", ID: "b1", Radius: -1},
		{Cmd: "use_item", ID: "b1"},
	} {
		if err := client.SendCommand(cmd); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case name := <-firstAction:
		if name != "use_item" {
			t.Fatalf("参数拒绝后服务端仍收到 %s", name)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("服务端未收到合法的 use_item")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	var codes []string
	for event := range client.Events() {
		if event.Event == "action_error" {
			codes = append(codes, event.ErrorCode)
		}
	}
	if strings.Join(codes, ",") != "ACTION_INVALID_ARGUMENT,ACTION_INVALID_ARGUMENT,ACTION_INVALID_ARGUMENT" {
		t.Fatalf("动作错误码不一致: %v", codes)
	}
}

func TestIPCValidMoveAndInteractionReachServer(t *testing.T) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatalf("装载协议失败: %v", err)
	}
	move, use := make(chan struct{}, 1), make(chan struct{}, 1)
	server := &testkit.MockServer{
		Addr: "127.0.0.1:0",
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			id, n := binary.Uvarint(frame)
			if n <= 0 {
				return
			}
			name, ok := reg.PacketName("play", "toServer", int32(id))
			if !ok {
				return
			}
			// 直接核对上行帧，避免初始定位被计入动作，或通知与计数更新发生错序。
			body := frame[n:]
			var observed chan<- struct{}
			switch name {
			case "position", "position_look":
				if len(body) < 25 || math.Float64frombits(binary.BigEndian.Uint64(body)) != 1 ||
					math.Float64frombits(binary.BigEndian.Uint64(body[8:])) != 64 ||
					math.Float64frombits(binary.BigEndian.Uint64(body[16:])) != -2 {
					return
				}
				observed = move
			case "use_item":
				if len(body) < 2 || body[0] != 0 {
					return
				}
				observed = use
			default:
				return
			}
			select {
			case observed <- struct{}{}:
			default:
			}
		},
	}
	if err := server.Listen(); err != nil {
		t.Fatalf("mock 服务器启动失败: %v", err)
	}
	defer server.Close()

	client, err := ipcclient.Spawn(buildIPCTestBinary(t))
	if err != nil {
		t.Fatalf("启动 IPC 测试程序失败: %v", err)
	}
	defer client.Close()
	if err := client.SpawnBot("b1", server.BoundAddr().String(), "contract", 763); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	connected := false
	for !connected {
		select {
		case event, ok := <-client.Events():
			if !ok || event.Event == "action_error" || event.Event == "connect_failed" {
				t.Fatalf("spawn 失败: %+v", event)
			}
			connected = event.Event == "connected" && event.ID == "b1"
		case <-deadline.C:
			t.Fatal("IPC 未进入 connected")
		}
	}
	if err := client.SendCommand(ipcclient.Command{Cmd: "move", ID: "b1", X: 1, Y: 64, Z: -2}); err != nil {
		t.Fatal(err)
	}
	if err := client.Send(map[string]any{"cmd": "use_item", "id": "b1", "hand": 0}); err != nil {
		t.Fatal(err)
	}
	seenMove, seenUse := false, false
	deadline.Reset(10 * time.Second)
	for !seenMove || !seenUse {
		select {
		case <-move:
			seenMove = true
		case <-use:
			seenUse = true
		case event, ok := <-client.Events():
			if !ok || event.Event == "action_error" || event.Event == "disconnected" {
				t.Fatalf("合法动作执行失败: %+v", event)
			}
		case <-deadline.C:
			t.Fatalf("服务端未观察到合法动作: move=%t use_item=%t", seenMove, seenUse)
		}
	}
	if err := client.Close(); err != nil {
		t.Fatalf("IPC 正常退出失败: %v", err)
	}
	var tail []ipcclient.Event
	for event := range client.Events() {
		tail = append(tail, event)
	}
	if eventNames(tail) != "disconnected,exiting" || tail[0].ID != "b1" || tail[1].Reason != "quit" {
		t.Fatalf("IPC 退出事件不完整或顺序异常: %+v", tail)
	}
}

func TestIPCEntityInteractionHand(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := newIPCSession()
	b := newIPCBot(ipcCommand{Username: "Example", Protocol: 763}, s.registry)
	connected := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		if err := b.ConnectContext(t.Context(), ln.Addr().String()); err != nil {
			done <- err
			return
		}
		close(connected)
		done <- b.Run()
	}()
	peer := (&batchFixture{ln: ln}).accept(t)
	defer peer.Close()
	peer.spawn(t)
	<-connected
	select {
	case <-b.Spawned():
	case err := <-done:
		t.Fatalf("提前断开 %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("未出生")
	}
	defer func() { b.Close(); <-done }()
	b.Entities.HandlePacket("named_entity_spawn", map[string]any{"entityId": int32(7)})
	var input ipcCommand
	if err := json.Unmarshal([]byte(`{"cmd":"interact_entity","entity":7,"hand":1}`), &input); err != nil {
		t.Fatal(err)
	}
	if err := s.runAction(input, &ipcBot{b: b}, nil); err != nil {
		t.Fatal(err)
	}
	for {
		got := configFrame(t, peer.r)
		if len(got) == 0 || got[0] != 0x10 {
			continue
		}
		if !bytes.Equal(got, []byte{0x10, 7, 0, 1, 0}) {
			t.Fatalf("副手交互上行错误 %x", got)
		}
		break
	}
}
