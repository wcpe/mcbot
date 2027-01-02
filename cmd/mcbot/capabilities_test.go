package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

func TestRunCapabilitiesOffline(t *testing.T) {
	for _, tc := range []struct {
		version  string
		protocol int32
	}{{"1.20.1", 763}, {"1.21.1", 767}} {
		var previous string
		for _, arg := range []string{tc.version, fmt.Sprint(tc.protocol)} {
			var out, stderr bytes.Buffer
			args := []string{"--json", "--protocol", arg, "--require", "chat, switch_item", "--require", "jump"}
			if code := runCapabilities(args, &out, &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("查询 %s 失败 code=%d stderr=%s", arg, code, &stderr)
			}
			if previous != "" && previous != out.String() {
				t.Fatalf("%s 和 %d 的结果或顺序不一致", tc.version, tc.protocol)
			}
			previous = out.String()
			var caps ipcclient.Capabilities
			if err := json.Unmarshal(out.Bytes(), &caps); err != nil {
				t.Fatal(err)
			}
			if caps.Scope != "offline" || caps.ConnectionState != "offline" || caps.SessionReady ||
				caps.GameProtocol != tc.protocol || caps.GameVersion != tc.version || !caps.ProtocolSupported ||
				!slices.Contains(caps.SupportedGameProtocols, tc.protocol) || !slices.IsSorted(caps.SupportedGameProtocols) ||
				caps.ApplicationVersion == "" || caps.Transport != ipcclient.TransportName || caps.IPCVersion != ipcclient.ProtocolVersion {
				t.Fatalf("离线元数据错误 %+v", caps)
			}
			if !slices.Equal(caps.CLIModProfiles, []string{"vanilla", "fabric", "forge", "neoforge"}) ||
				!slices.Equal(caps.IPCSpawnProfiles, []string{"vanilla", "fabric", "forge", "neoforge"}) || len(caps.WorkerFeatures) == 0 {
				t.Fatalf("画像或 Worker 作用域错误 %+v", caps)
			}
			if strings.Join(caps.Events, ",") != "action,action_error,behavior_changed,capabilities,connect_failed,connected,disconnected,exiting,inventory,login,message,negotiated,payload,pong,protocol_error,ready,reconnect,respawned,spawned,state,subscribed,telemetry,unsubscribed" {
				t.Fatalf("事件清单错误 %v", caps.Events)
			}
			stream := caps.EventStream
			if stream == nil || !slices.Equal(stream.Categories, []string{"block_change", "inventory", "message", "payload", "position_correction", "state"}) ||
				stream.PayloadEncoding != "base64" || stream.MaxChannelBytes != 128 || stream.MaxOutboundPayloadBytes != 32767 || stream.MaxInboundPayloadBytes != 1048576 ||
				stream.MaxCommandBytes != 1<<20 || stream.MaxEventBytes != 2<<20 || stream.MaxControlFrames != 128 ||
				stream.MaxControlBytes != 4<<20 || stream.MaxSubscriptions != 4096 || stream.MaxSubscriptionsPerBot != 8 || stream.MaxSubscriptionIDBytes != 128 {
				t.Fatalf("事件类别或帧与队列上限错误 %+v", stream)
			}
			var names []string
			for _, a := range caps.Actions {
				if !a.RequiresConnection || !a.SupportsAsync || !a.ProtocolSupported || a.Available || a.UnavailableReason != "ACTION_NOT_CONNECTED" {
					t.Fatalf("离线动作状态错误 %+v", a)
				}
				names = append(names, a.Name)
			}
			if strings.Join(names, ",") != "attack,behave,chat,close_window,command,dig,interact_entity,jump,look,look_move,move,move_to,register_channel,respawn,send_payload,swing,switch_item,unregister_channel,use_item,wait_message" {
				t.Fatalf("包含未注册动作或遗漏普通 IPC 动作 %v", names)
			}
		}
	}
}

func TestRunCapabilitiesPreflightErrors(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		reason string
	}{
		{[]string{"--protocol", "999"}, "game_protocol_unsupported"},
		{[]string{"--require", "move,click_slot"}, "ACTION_UNSUPPORTED"},
		{[]string{"--require", "invented"}, "required_actions[0]"},
		{[]string{"--require", "move,"}, "不能为空"},
		{[]string{"extra"}, "位置参数"},
	} {
		var out, stderr bytes.Buffer
		code := runCapabilities(append([]string{"--json"}, tc.args...), &out, &stderr)
		if code != 2 || out.Len() != 0 || !strings.Contains(stderr.String(), tc.reason) {
			t.Fatalf("错误预检结果不符 args=%v code=%d stdout=%q stderr=%q", tc.args, code, out.String(), stderr.String())
		}
	}
}

func TestCapabilitiesDiagnosticsDoNotEchoInvalidValues(t *testing.T) {
	const marker = "private-input-example"
	for _, args := range [][]string{
		{"--protocol", marker},
		{"--require", "move," + marker},
		{"--require", marker + ","},
		{"--json=" + marker},
		{"--" + marker},
	} {
		var out, stderr bytes.Buffer
		code := runCapabilities(args, &out, &stderr)
		if code != 2 || out.Len() != 0 || stderr.Len() == 0 || strings.Contains(stderr.String(), marker) {
			t.Fatalf("无效参数未安全拒绝 code=%d stdout=%q stderr=%q", code, &out, &stderr)
		}
	}
	var out, help bytes.Buffer
	if code := runCapabilities([]string{"--help"}, &out, &help); code != 0 || out.Len() != 0 || !strings.Contains(help.String(), "-require") {
		t.Fatal("帮助信息应能正常显示")
	}
}

func TestCapabilitiesCommandIsolation(t *testing.T) {
	for _, args := range [][]string{
		{"capabilities", "-ipc"}, {"-ipc", "capabilities", "--json"},
		{"--worker-epoch-generation=7", "capabilities"}, {"capabilities", "--worker-epoch-generation=7"},
	} {
		if code := runCLI(args); code != 2 {
			t.Fatalf("能力查询和长驻模式混用 %v 返回 %d", args, code)
		}
	}
}

func TestIPCCapabilitiesPreflight(t *testing.T) {
	input := `{"cmd":"capabilities"}
{"cmd":"negotiate","ipc_versions":[1],"required_actions":["chat"]}
{"cmd":"negotiate","ipc_versions":[1]}
{"cmd":"ping","required_actions":["chat"]}
{"cmd":"capabilities","request_id":"bad-version","game_protocol":999}
{"cmd":"capabilities","request_id":"bad-action","required_actions":["move","place"]}
{"cmd":"capabilities","request_id":"ok","required_actions":["move","jump"]}
{"cmd":"quit"}
`
	events := runIPCTranscript(t, input)
	if got := eventNames(events); got != "ready,protocol_error,protocol_error,negotiated,protocol_error,protocol_error,action_error,capabilities,exiting" {
		t.Fatalf("预检事件顺序错误 %s", got)
	}
	if events[1].ErrorCode != "ipc_negotiation_required" || events[2].ErrorCode != "ipc_invalid_field" ||
		events[4].ErrorCode != "ipc_invalid_field" || events[5].ErrorCode != "game_protocol_unsupported" || events[5].RequestID != "bad-version" ||
		events[6].ErrorCode != "ACTION_UNSUPPORTED" || events[6].RequestID != "bad-action" || events[6].Action != "" ||
		events[6].RequiredActionIndex == nil || *events[6].RequiredActionIndex != 1 || strings.Contains(events[6].Error, "place") ||
		events[7].RequestID != "ok" || events[7].Capabilities == nil || events[7].Capabilities.GameProtocol != 763 {
		t.Fatalf("预检错误或请求关联不符 %+v", events)
	}
}

func capabilityAction(t *testing.T, caps *ipcclient.Capabilities, name string) ipcclient.CapabilityAction {
	t.Helper()
	for _, a := range caps.Actions {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("找不到动作 %q", name)
	return ipcclient.CapabilityAction{}
}

func TestIPCCapabilitiesFollowConnection(t *testing.T) {
	f := startIPCProcessFixture(t)
	f.waitFor(func(e ipcEvent) bool { return e.Event == "ready" }, "ready")
	f.send(`{"cmd":"negotiate","ipc_versions":[1]}`)
	f.waitFor(func(e ipcEvent) bool { return e.Event == "negotiated" }, "negotiated")
	response := func(id, event, code string) ipcEvent {
		t.Helper()
		ev := f.waitFor(func(e ipcEvent) bool { return e.RequestID == id }, id)
		if ev.Event != event || ev.ErrorCode != code || ev.ID != "b1" || (event == "capabilities" && ev.Capabilities == nil) {
			t.Fatalf("请求 %s 的响应错误 %+v", id, ev)
		}
		return ev
	}
	disconnected := func() {
		t.Helper()
		f.send(`{"cmd":"capabilities","request_id":"absent","id":"b1"}`)
		ev := response("absent", "capabilities", "")
		caps := ev.Capabilities
		if caps.Scope != "connection" || caps.ConnectionState != "disconnected" || caps.SessionReady ||
			caps.GameProtocol != 0 || caps.ProtocolSupported || ev.Generation != 0 || capabilityAction(t, caps, "switch_item").Available {
			t.Fatalf("断开后仍报告旧连接 %+v", caps)
		}
		f.send(`{"cmd":"capabilities","request_id":"need","id":"b1","required_actions":["switch_item"]}`)
		response("need", "action_error", "ACTION_NOT_CONNECTED")
		f.send(`{"cmd":"switch_item","request_id":"call","id":"b1","slot":4}`)
		response("call", "action_error", "ACTION_NOT_CONNECTED")
	}
	disconnected()
	var previous uint64
	// 用两个协议各自的线上包号和原始槽位字节断言，不调用被测能力查询获得期望值。
	for _, tc := range []struct {
		protocol   int32
		slotPacket byte
	}{{763, 0x28}, {767, 0x2f}} {
		observed := make(chan net.Conn, 1)
		server := &testkit.MockServer{
			Addr: "127.0.0.1:0", Configuration: true,
			OnServerboundFrame: func(conn net.Conn, frame []byte) {
				if bytes.Equal(frame, []byte{tc.slotPacket, 0, 4}) {
					select {
					case observed <- conn:
					default:
					}
				}
			},
		}
		if err := server.Listen(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = server.Close() })
		f.send(`{"cmd":"spawn","request_id":"spawn","ipc_version":1,"id":"b1","addr":%q,"game_protocol":%d,"username":"probe"}`, server.BoundAddr().String(), tc.protocol)
		gen := response("spawn", "connected", "").Generation
		if gen <= previous {
			t.Fatalf("连接代次未推进 %d -> %d", previous, gen)
		}
		previous = gen
		f.send(`{"cmd":"capabilities","request_id":"mismatch","id":"b1","game_protocol":%d}`, tc.protocol+1)
		response("mismatch", "protocol_error", "game_protocol_mismatch")
		f.send(`{"cmd":"capabilities","request_id":"caps","id":"b1","required_actions":["switch_item"]}`)
		ev := response("caps", "capabilities", "")
		caps := ev.Capabilities
		slot := capabilityAction(t, caps, "switch_item")
		if ev.Generation != gen || caps.ConnectionState != "connected" || caps.GameProtocol != tc.protocol || !caps.SessionReady ||
			!slot.Available || slot.UnavailableReason != "" || !slot.ProtocolSupported {
			t.Fatalf("连接能力与当前 Bot 不符 %+v", caps)
		}
		for _, name := range []string{"jump", "move_to"} {
			a := capabilityAction(t, caps, name)
			if !a.ProtocolSupported || a.Available || a.UnavailableReason != "ACTION_NOT_READY" {
				t.Fatalf("未收到位置时的状态错误 %+v", a)
			}
			f.send(`{"cmd":"capabilities","request_id":"wait","id":"b1","required_actions":[%q]}`, name)
			failed := response("wait", "action_error", "ACTION_NOT_READY")
			if failed.Action != name || failed.RequiredActionIndex == nil || *failed.RequiredActionIndex != 0 {
				t.Fatalf("已注册动作缺少失败位置或名称 %+v", failed)
			}
			f.send(`{"cmd":%q,"id":"b1"}`, name)
			response("", "action_error", "ACTION_NOT_READY")
			f.send(`{"cmd":%q,"request_id":%q,"id":"b1"}`, name, name)
			if response(name, "action", "").Status != "accepted" || response(name, "action", "ACTION_NOT_READY").Status != "failed" {
				t.Fatalf("%s 未就绪时的异步终态不正确", name)
			}
		}
		f.send(`{"cmd":"invented","request_id":"unknown","id":"b1"}`)
		response("unknown", "action_error", "ACTION_UNSUPPORTED")
		f.send(`{"cmd":"switch_item","request_id":"slot","id":"b1","slot":4}`)
		if response("slot", "action", "").Status != "accepted" || response("slot", "action", "").Status != "completed" {
			t.Fatal("切换槽位未完成")
		}
		select {
		case conn := <-observed:
			if tc.protocol == 767 {
				_ = conn.Close()
			} else {
				f.send(`{"cmd":"disconnect","id":"b1"}`)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("服务端未收到协议 %d 的槽位包", tc.protocol)
		}
		// 主动 disconnect 仍为正常离场，对端关闭则必须能按原连接请求归因。
		wantCode := ""
		if tc.protocol == 767 {
			wantCode = "CONNECT_ENDED"
		}
		left := response("spawn", "disconnected", wantCode)
		if left.Generation != gen || left.Reason == "" || left.Fatal || left.Retryable {
			t.Fatalf("断线错误分类或代次错误 %+v", left)
		}
		disconnected()
	}
	finishIPCProcessFixture(f)
}

func BenchmarkIPCCapabilities(b *testing.B) {
	s := newIPCSession()
	c := ipcCommand{GameProtocol: 767, RequiredActions: []string{bot.ActionMove}}
	if ev := s.capabilities(c, nil); ev.Capabilities == nil {
		b.Fatal(ev.Error)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = s.capabilities(c, nil)
	}
}

func TestProtocolActionsMatrixForEveryImportedMcprotoProtocol(t *testing.T) {
	s := newIPCSession()
	for _, spec := range data.VersionManifest() {
		if spec.Status != data.VersionStable {
			t.Fatalf("非稳定协议 %d", spec.Protocol)
		}
		actions, err := s.protocolActions(spec.Protocol)
		if err != nil {
			t.Fatalf("协议 %d 动作矩阵装载失败: %v", spec.Protocol, err)
		}
		for _, name := range []string{"chat", "command", "wait_message", "move", "look_move", "switch_item"} {
			if action, ok := actions[name]; !ok || action.run == nil {
				t.Fatalf("协议 %d 缺少实际验收的动作 %s", spec.Protocol, name)
			}
		}
		if spec.Protocol < 759 && (actions["chat"].packet != "chat" || actions["command"].packet != "chat") {
			t.Fatalf("协议 %d 旧版聊天动作映射错误", spec.Protocol)
		}
		e := s.capabilities(ipcCommand{GameProtocol: spec.Protocol}, nil)
		if e.Capabilities == nil || e.Capabilities.GameVersion != spec.GameVersion {
			t.Fatalf("协议 %d 缺少主版本名", spec.Protocol)
		}
		p := spec.Protocol
		expect := map[string]string{"swing": "arm_animation", "use_item": "use_item", "attack": "use_entity"}
		if p < 107 {
			expect["use_item"] = "block_place"
		}
		if p >= 775 {
			expect["attack"] = "attack"
		}
		if p >= 777 {
			expect["swing"] = "punch"
		}
		for name, pkt := range expect {
			item := capabilityAction(t, e.Capabilities, name)
			if !item.ProtocolSupported || item.WirePacket != pkt {
				t.Errorf("%d %s 路由到 %q", p, name, item.WirePacket)
			}
		}
		if e.Capabilities.WithServer("mod_negotiation", true) != "unverified" || e.Capabilities.WithServer("mod_negotiation", false) != "server_unavailable" || e.Capabilities.WithServer("missing", false) != "unsupported" {
			t.Fatalf("协议 %d 服务端能力收窄错误", p)
		}
		features := e.Capabilities.GameFeatures
		if (features["offhand"] == "supported") != (p >= 107) || features["mod_negotiation"] != "unverified" || features["login"] != "supported" {
			t.Errorf("%d 错误能力 %+v", p, features)
		}
	}
	if ipcActions["chat"].packet != "chat_message" || ipcActions["command"].packet != "chat_command" {
		t.Fatal("旧版查询污染了全局动作表")
	}
}

func TestWorkerAndDefaultIPCResolveEveryRelease(t *testing.T) {
	session := newIPCSession()
	releases := version.Releases()
	if len(releases) != 86 || len(data.Versions) != 54 || len(data.PendingVersions) != 0 {
		t.Fatal("消费模块未覆盖全部稳定正式版")
	}
	for name, p := range releases {
		for _, input := range []string{name, fmt.Sprint(p)} {
			cfg := jmBotConfig{ID: "test", Username: "Example", Host: "127.0.0.1", Port: 25565, Version: input}
			inst, err := cfg.prepare()
			if err != nil || inst == nil || inst.cfg.Version != input {
				t.Fatalf("%s Worker 准入失败 %v", input, err)
			}
		}
		ev := session.capabilities(ipcCommand{GameProtocol: p, RequiredActions: []string{"use_item", "attack", "swing", "switch_item", "wait_message", "move", "chat", "dig"}}, nil)
		if ev.Event != "capabilities" || ev.Capabilities == nil || !ev.Capabilities.ProtocolSupported || ev.Capabilities.GameProtocol != p || !slices.Equal(ev.Capabilities.SupportedGameProtocols, data.Versions) {
			t.Fatalf("%s 普通 IPC 未通过稳定准入", name)
		}
	}
	for _, input := range []string{"1.7.1", "26.4.2", "6", "780", "1.21-pre1"} {
		cfg := jmBotConfig{ID: "test", Username: "Example", Host: "127.0.0.1", Port: 25565, Version: input}
		if _, err := cfg.prepare(); err == nil {
			t.Errorf("Worker 接纳未知版本 %s", input)
		}
	}
}
