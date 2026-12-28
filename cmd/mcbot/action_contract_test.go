package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

func TestOperationActionRequestMapping(t *testing.T) {
	position := &point{X: 1.5, Y: 64, Z: -2.5}
	cases := []struct {
		name string
		op   operation
		kind string
	}{
		{name: "走向目标", op: operation{Action: "move", Pos: position}, kind: bot.ActionMoveTo},
		{name: "显式走向目标", op: operation{Action: "move_to", Pos: position}, kind: bot.ActionMoveTo},
		{name: "位置视角", op: operation{Action: "look_move", Pos: position, Yaw: 90, Pitch: 10}, kind: bot.ActionLookMove},
		{name: "使用物品", op: operation{Action: "use_item", Hand: 1}, kind: bot.ActionUseItem},
		{name: "实体交互", op: operation{Action: "interact_entity", Entity: 7}, kind: bot.ActionInteractEntity},
		{name: "重生", op: operation{Action: "respawn"}, kind: bot.ActionRespawn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request, ok := tc.op.actionRequest()
			if !ok || request.Kind != tc.kind {
				t.Fatalf("动作映射=%+v, ok=%v, 期望=%s", request, ok, tc.kind)
			}
			if err := tc.op.validate(); err != nil {
				t.Fatalf("动作验证失败: %v", err)
			}
		})
	}
}

func TestOperationActionValidationMatchesIPCContract(t *testing.T) {
	cases := []struct {
		name string
		op   operation
		code string
	}{
		{name: "非法坐标", op: operation{Action: "move", Pos: &point{X: 3.1e7, Y: 64, Z: 0}}, code: bot.ActionErrorInvalidArgument},
		{name: "越界槽位", op: operation{Action: "switch_item", Slot: 9}, code: bot.ActionErrorInvalidArgument},
		{name: "无效实体", op: operation{Action: "interact_entity", Entity: 0}, code: bot.ActionErrorInvalidArgument},
		{name: "未知动作", op: operation{Action: "unknown"}, code: bot.ActionErrorUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.op.validate()
			if err == nil {
				t.Fatal("动作应被拒绝")
			}
			if coded, ok := err.(interface{ ErrorCode() string }); ok {
				if coded.ErrorCode() != tc.code {
					t.Fatalf("错误码=%s, 期望=%s", coded.ErrorCode(), tc.code)
				}
				return
			}
			// operation 的未知动作仍保留旧的同步校验错误，这里确认它不会被默许。
			if tc.code != bot.ActionErrorUnsupported {
				t.Fatalf("错误未提供动作错误码: %v", err)
			}
		})
	}
}

func TestBotOpUsesSharedActionValidation(t *testing.T) {
	b := &bot.Bot{}
	_, err := b.VanillaOp("held_item", json.RawMessage(`{"slot":9}`))
	if err == nil {
		t.Fatal("越界快捷栏动作应被拒绝")
	}
	if structuredErrorCode(err) != bot.ActionErrorInvalidArgument {
		t.Fatalf("bot_op 错误码=%s, 期望=%s", structuredErrorCode(err), bot.ActionErrorInvalidArgument)
	}
}

// TestActionEntryParity 用相同操作验证各入口的拒绝原因及线上字段。
// 使用独立连接，避免把其他入口的帧或初始定位计作本次动作。
func TestActionEntryParity(t *testing.T) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatal(err)
	}
	type frame struct {
		name string
		body []byte
	}
	inputs := []struct {
		kind  string
		args  string
		op    operation
		valid bool
	}{
		{"switch_item", `{"slot":9}`, operation{Slot: 9}, false},
		{"interact_entity", `{"entityId":-2}`, operation{Entity: -2}, false},
		{"look_move", `{"x":31000000,"y":64}`, operation{Pos: &point{X: 31000000, Y: 64}}, false},
		{"move_to", `{"radius":-1}`, operation{Pos: &point{}, Radius: -1}, false},
		{"move_to", `{"radius":0}`, operation{Pos: &point{}}, true},
		{"look_move", `{"x":1.5,"y":64,"z":-2.5,"yaw":90,"pitch":10}`, operation{
			Pos: &point{X: 1.5, Y: 64, Z: -2.5}, Yaw: 90, Pitch: 10}, true},
		{"use_item", `{"hand":1}`, operation{Hand: 1}, true},
	}
	for _, entry := range []string{"Go", "IPC", "Worker", "bot_op"} {
		t.Run(entry, func(t *testing.T) {
			frames := make(chan frame, 16)
			server := &testkit.MockServer{Addr: "127.0.0.1:0", OnServerboundFrame: func(_ net.Conn, raw []byte) {
				id, n := binary.Uvarint(raw)
				if n <= 0 {
					return
				}
				name, _ := reg.PacketName("play", "toServer", int32(id))
				switch name {
				case "held_item_slot", "use_entity", "position_look", "use_item":
					select {
					case frames <- frame{name, append([]byte(nil), raw[n:]...)}:
					default:
					}
				}
			}}
			if err := server.Listen(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			b := &bot.Bot{Username: "contract", Protocol: 763}
			if err := b.Connect(server.BoundAddr().String()); err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			session := &ipcSession{ctx: t.Context()}
			caps := newBotScenarioCapabilities(&jmBotInstance{b: b})
			for _, in := range inputs {
				var err error
				switch entry {
				case "Go":
					r := bot.ActionRequest{Kind: in.kind}
					if err := json.Unmarshal([]byte(in.args), &r); err != nil {
						t.Fatal(err)
					}
					err = b.ExecuteAction(t.Context(), r)
				case "IPC":
					cmd := ipcCommand{Cmd: in.kind, Entity: in.op.Entity}
					if err := json.Unmarshal([]byte(in.args), &cmd); err != nil {
						t.Fatal(err)
					}
					err = session.runAction(cmd, &ipcBot{b: b}, nil)
				case "Worker":
					in.op.Action = in.kind
					err = runOperation(t.Context(), b, in.op)
				case "bot_op":
					name := in.kind
					if name == "switch_item" {
						name = "held_item"
					}
					_, err = caps.vanillaOp(name, json.RawMessage(in.args))
				}
				if in.valid {
					if err != nil {
						t.Fatalf("%s: %v", in.kind, err)
					}
				} else if err == nil || structuredErrorCode(err) != bot.ActionErrorInvalidArgument {
					t.Errorf("%s 未按无效参数拒绝: %v", in.kind, err)
				}
			}
			// 同一连接按序到达，最后的使用物品帧作为屏障，避免仅凭瞬时计数断言没有发包。
			next := func(name string) []byte {
				t.Helper()
				select {
				case f := <-frames:
					if f.name != name {
						t.Fatalf("服务端收到 %s，期望 %s", f.name, name)
					}
					return f.body
				case <-time.After(5 * time.Second):
					t.Fatalf("等待 %s 超时", name)
					return nil
				}
			}
			p := next("position_look")
			if len(p) != 33 || math.Float64frombits(binary.BigEndian.Uint64(p)) != 1.5 ||
				math.Float64frombits(binary.BigEndian.Uint64(p[8:])) != 64 ||
				math.Float64frombits(binary.BigEndian.Uint64(p[16:])) != -2.5 ||
				math.Float32frombits(binary.BigEndian.Uint32(p[24:])) != 90 ||
				math.Float32frombits(binary.BigEndian.Uint32(p[28:])) != 10 {
				t.Fatalf("服务端位置或视角不符: %x", p)
			}
			if p := next("use_item"); len(p) != 2 || p[0] != 1 || p[1] != 1 {
				t.Fatalf("服务端副手或序号不符: %x", p)
			}
		})
	}
}
