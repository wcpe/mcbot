package main

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestBotOpActionDispatch bot_op 把 op/args 原样交给原版操作面，
// 成功、失败与等待出生三种状态都必须真实反映。
func TestBotOpActionDispatch(t *testing.T) {
	caps := &stubScenarioCaps{spawned: true, opOut: map[string]any{"ok": true}}
	action := &botOpAction{}
	ctx := &scenarioActionContext{
		Step:         scenarioStep{Type: "bot_op", Op: "set_sneaking", Args: json.RawMessage(`{"on":true}`)},
		Capabilities: caps,
		StartedAt:    1000,
	}
	result := action.start(ctx)
	if result.State != "succeeded" {
		t.Fatalf("state=%s message=%s", result.State, result.Message)
	}
	if caps.opName != "set_sneaking" || string(caps.opArgs) != `{"on":true}` {
		t.Fatalf("op=%s args=%s", caps.opName, caps.opArgs)
	}
	if action.tick(ctx, 1001).State != "succeeded" {
		t.Fatal("完成后的 tick 应保持终态")
	}

	failing := &stubScenarioCaps{spawned: true, opErr: errors.New("协议不支持")}
	failAction := &botOpAction{}
	failCtx := &scenarioActionContext{
		Step:         scenarioStep{Type: "bot_op", Op: "steer_vehicle"},
		Capabilities: failing,
		StartedAt:    1000,
	}
	if got := failAction.start(failCtx); got.State != "failed" || got.ErrorCode != "ACTION_INTERNAL_ERROR" {
		t.Fatalf("失败形态=%+v", got)
	}

	waiting := &stubScenarioCaps{}
	waitAction := &botOpAction{}
	waitCtx := &scenarioActionContext{
		Step:         scenarioStep{Type: "bot_op", Op: "state"},
		Capabilities: waiting,
		StartedAt:    1000,
	}
	if got := waitAction.start(waitCtx); got.State != "running" {
		t.Fatalf("未出生应等待: %+v", got)
	}
	waiting.spawned = true
	if got := waitAction.tick(waitCtx, 1100); got.State != "succeeded" {
		t.Fatalf("出生后应执行: %+v", got)
	}
}
