package main

import (
	"encoding/json"
	"testing"
)

func TestAttackUntilDeadlineConditions(t *testing.T) {
	probeDone := &attackUntilAction{probeEvents: map[string]bool{"boss_hit": true}}
	evidenceTrue := true
	evidenceAction := &attackUntilAction{clientAttackAttempts: 2, evidenceSatisfied: &evidenceTrue}
	cases := []struct {
		name     string
		step     scenarioStep
		action   *attackUntilAction
		wantCode string
	}{
		{
			name:   "legacy duration success",
			step:   scenarioStep{Stop: attackStop{DurationMS: 1000}, LegacyDurationSuccess: true},
			action: &attackUntilAction{},
		},
		{
			name:     "no conditions configured",
			step:     scenarioStep{Stop: attackStop{DurationMS: 1000}},
			action:   &attackUntilAction{clientAttackAttempts: 5},
			wantCode: "ATTACK_ASSERTION_UNMET",
		},
		{
			name:     "trusted configured unmet",
			step:     scenarioStep{Stop: attackStop{DurationMS: 1000, DamageAtLeast: 10}},
			action:   &attackUntilAction{damage: 4, clientAttackAttempts: 5},
			wantCode: "ATTACK_ASSERTION_UNMET",
		},
		{
			name:   "trusted configured met",
			step:   scenarioStep{Stop: attackStop{DurationMS: 1000, DamageAtLeast: 10}},
			action: &attackUntilAction{damage: 10},
		},
		{
			name:     "activity only unmet",
			step:     scenarioStep{Stop: attackStop{DurationMS: 1000, MinClientAttackAttempts: 3}},
			action:   &attackUntilAction{clientAttackAttempts: 2},
			wantCode: "ATTACK_ACTIVITY_UNMET",
		},
		{
			name:   "activity only met",
			step:   scenarioStep{Stop: attackStop{DurationMS: 1000, MinClientAttackAttempts: 3}},
			action: &attackUntilAction{clientAttackAttempts: 3},
		},
		{
			name:     "trusted unmet cannot be masked by activity",
			step:     scenarioStep{Stop: attackStop{DurationMS: 1000, DamageAtLeast: 10, MinClientAttackAttempts: 2}},
			action:   &attackUntilAction{damage: 1, clientAttackAttempts: 2},
			wantCode: "ATTACK_ASSERTION_UNMET",
		},
		{
			name:     "activity unmet cannot be masked by trusted",
			step:     scenarioStep{Stop: attackStop{DurationMS: 1000, DamageAtLeast: 10, MinClientAttackAttempts: 2}},
			action:   &attackUntilAction{damage: 10, clientAttackAttempts: 1},
			wantCode: "ATTACK_ACTIVITY_UNMET",
		},
		{
			name:   "both conditions met",
			step:   scenarioStep{Stop: attackStop{DurationMS: 1000, DamageAtLeast: 10, MinClientAttackAttempts: 2}},
			action: &attackUntilAction{damage: 10, clientAttackAttempts: 2},
		},
		{
			name:   "probe event condition met",
			step:   scenarioStep{Stop: attackStop{DurationMS: 1000, ProbeEvent: "boss_hit"}},
			action: probeDone,
		},
		{
			name: "evidence and activity met",
			step: scenarioStep{Stop: attackStop{
				DurationMS: 1000, MinDamageEventsPerWindow: 1,
				EvidenceWindowMS: 1000, MinClientAttackAttempts: 2,
			}},
			action: evidenceAction,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &scenarioActionContext{Step: tc.step}
			result := tc.action.finishAtDeadline(ctx)
			if tc.wantCode == "" {
				if result.State != "succeeded" {
					t.Fatalf("应成功，实际 %+v", result)
				}
				return
			}
			if result.State != "failed" || result.ErrorCode != tc.wantCode {
				t.Fatalf("期望 failed/%s，实际 %+v", tc.wantCode, result)
			}
		})
	}
}

func TestAttackUntilActivityOnlyWaitsForDuration(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: 64, Z: 0}}
	step := scenarioStep{
		ID: "soak", Type: "attack_until", AttackIntervalMS: 600,
		Stop: attackStop{DurationMS: 60_000, MinClientAttackAttempts: 1},
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 61_000, Seed: 7, BotOrdinal: 1,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("启动应 running: %+v", result)
	}
	action.clientAttackAttempts = 1
	if result := action.tick(ctx, 2000); result.State != "running" {
		t.Fatalf("仅活跃度下限不得提前结束长稳动作: %+v", result)
	}
	if result := action.tick(ctx, 61_000); result.State != "succeeded" {
		t.Fatalf("到期达到活跃度下限应成功: %+v", result)
	}
}

type vitalsTestCaps struct {
	arrivalTestCaps
	healthValue float32
	known       bool
}

func (c *vitalsTestCaps) health() (float32, bool) { return c.healthValue, c.known }

func TestWaitReportsVitals(t *testing.T) {
	caps := &vitalsTestCaps{healthValue: 20, known: true}
	ctx := &scenarioActionContext{
		Step:         scenarioStep{ID: "hold", Type: "wait", DurationMS: 100},
		Capabilities: caps,
	}
	action := &waitAction{}
	_ = action.start(ctx)
	caps.healthValue = 17
	_ = action.tick(ctx, 50)
	caps.healthValue = 12
	result := action.tick(ctx, 100)
	if result.State != "succeeded" {
		t.Fatalf("到期应成功: %+v", result)
	}
	values, ok := result.Result.(map[string]any)
	if !ok {
		t.Fatalf("结果应为 map，实际 %T", result.Result)
	}
	if values["health"] != float32(12) || values["minHealth"] != float32(12) {
		t.Fatalf("生命观测不符: %+v", values)
	}
	if values["damageEvents"] != 2 {
		t.Fatalf("掉血次数应为 2，实际 %+v", values["damageEvents"])
	}
}

func TestAttackUntilEarlyCompletionRequiresTrustedAndActivity(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: 64, Z: 0}}
	step := scenarioStep{
		ID: "fight", Type: "attack_until", AttackIntervalMS: 600,
		Stop: attackStop{
			DurationMS: 60_000, DamageAtLeast: 10, MinClientAttackAttempts: 2,
		},
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 61_000, Seed: 7, BotOrdinal: 1,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("启动应 running: %+v", result)
	}
	action.clientAttackAttempts = 1
	signal := actionSignal{Type: "damage", Payload: json.RawMessage(`{"damage":10}`)}
	if result := action.signal(ctx, signal); result.State != "running" {
		t.Fatalf("活跃度未达下限时不得提前成功: %+v", result)
	}
	if !action.trustedSatisfied(step) {
		t.Fatal("可信伤害条件应已满足")
	}
	action.clientAttackAttempts = 2
	if result := action.tick(ctx, 2000); result.State != "succeeded" {
		t.Fatalf("可信断言与活跃度均满足后应提前成功: %+v", result)
	}
}

func TestAttackUntilObservationCompleteChecksActivity(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true}
	step := scenarioStep{
		ID: "fight", Type: "attack_until", AttackIntervalMS: 600,
		Stop: attackStop{
			DurationMS: 60_000, EvidenceWindowMS: 1000, MinDamageEventsPerWindow: 1,
			MinClientAttackAttempts: 2, SuccessPolicy: "all",
		},
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 61_000, Seed: 7, BotOrdinal: 1,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("启动应 running: %+v", result)
	}
	action.observationStart, action.hasObservationStart = 1000, true
	action.windowCounts[0] = 1
	action.clientAttackAttempts = 1
	complete := actionSignal{Type: "observation-complete", Payload: json.RawMessage(`{"observationCompleteUnixMs":2000}`)}
	if result := action.completeObservation(ctx, complete, map[string]any{"observationCompleteUnixMs": int64(2000)}); result.State != "failed" || result.ErrorCode != "ATTACK_ACTIVITY_UNMET" {
		t.Fatalf("窗口满足但活跃度不足应报 ATTACK_ACTIVITY_UNMET: %+v", result)
	}
	action.clientAttackAttempts = 2
	action.evidenceSatisfied = nil
	if result := action.completeObservation(ctx, complete, map[string]any{"observationCompleteUnixMs": int64(2000)}); result.State != "succeeded" {
		t.Fatalf("窗口与活跃度均满足应成功: %+v", result)
	}
}
