package main

import (
	"encoding/json"
	"testing"
)

func newCompletionTestRunner(t *testing.T, scenario *scenarioPlan, next func() string) *scenarioRunner {
	t.Helper()
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID: "bot-1", BotName: "BotOne", Username: "BotOne", RunID: "run-1",
		Generation: 3, CohortKey: "cohort", Scenario: scenario,
		Capabilities:    &stubScenarioCaps{},
		NextActionRunID: next,
	})
	if err != nil {
		t.Fatalf("创建 runner 失败: %v", err)
	}
	return runner
}

func TestScenarioRunnerCompletionEventSucceeded(t *testing.T) {
	runner := newCompletionTestRunner(t, &scenarioPlan{Key: "cohort"}, func() string { return newRunID() })
	if err := runner.start(1000); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	event, ok := runner.completionEvent(2500)
	if !ok {
		t.Fatal("成功终态应生成场景完成事件")
	}
	if event.StepID != scenarioCompleteStepID || event.Status != "succeeded" || event.ErrorCode != "" {
		t.Fatalf("成功完成事件字段不符: %+v", event)
	}
	if event.BotID != "bot-1" || event.SessionID != "run-1" || event.Generation != 3 || event.Attempt != 1 {
		t.Fatalf("完成事件关联字段不符: %+v", event)
	}
	if event.DurationMS != 1500 {
		t.Fatalf("完成事件时长不符: %d", event.DurationMS)
	}
	raw, err := json.Marshal(event.Result)
	if err != nil {
		t.Fatalf("结果序列化失败: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload["scenarioComplete"] != true || payload["outcome"] != "succeeded" {
		t.Fatalf("完成事件 result 不符: %s", raw)
	}
}

func TestScenarioRunnerCompletionEventFailedAndCancelled(t *testing.T) {
	scenario := &scenarioPlan{Key: "cohort", Steps: []scenarioStep{{
		ID: "wait", Type: "wait_spawn", MaxAttempts: 1, TimeoutMS: 100,
	}}}
	runner := newCompletionTestRunner(t, scenario, func() string { return newRunID() })
	if err := runner.start(1000); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	runner.tick(1200)
	if !runner.isTerminal() || runner.terminalOutcome() != "failed" {
		t.Fatalf("超时应进入 failed 终态")
	}
	failed, ok := runner.completionEvent(1200)
	if !ok || failed.Status != "failed" || failed.ErrorCode != "CONNECT_TIMEOUT" {
		t.Fatalf("失败完成事件字段不符: %+v", failed)
	}

	cancelledRunner := newCompletionTestRunner(t, &scenarioPlan{Key: "cohort", Steps: []scenarioStep{{
		ID: "wait", Type: "wait_spawn", MaxAttempts: 1, TimeoutMS: 1000,
	}}}, func() string { return newRunID() })
	if err := cancelledRunner.start(1000); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	cancelledRunner.cancel("人工停止", 1500)
	cancelled, ok := cancelledRunner.completionEvent(1500)
	if !ok || cancelled.Status != "cancelled" || cancelled.ErrorCode != "ACTION_CANCELLED" {
		t.Fatalf("取消完成事件字段不符: %+v", cancelled)
	}
}

func TestScenarioRunnerCompletionEventRequiresTerminalState(t *testing.T) {
	scenario := &scenarioPlan{Key: "cohort", Steps: []scenarioStep{{
		ID: "wait", Type: "wait_spawn", MaxAttempts: 1, TimeoutMS: 1000,
	}}}
	runner := newCompletionTestRunner(t, scenario, func() string { return newRunID() })
	if err := runner.start(1000); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	if _, ok := runner.completionEvent(1100); ok {
		t.Fatal("未终态不应生成场景完成事件")
	}
}
