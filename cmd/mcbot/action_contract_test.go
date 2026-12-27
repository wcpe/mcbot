package main

import (
	"encoding/json"
	"testing"

	"github.com/wcpe/mcbot/bot"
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
