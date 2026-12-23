package main

import "testing"

func TestScenarioRunnerIntrinsicDurationSettlesAtRunDeadline(t *testing.T) {
	tests := []struct {
		name string
		step scenarioStep
	}{
		{
			name: "wait",
			step: scenarioStep{ID: "wait", Type: "wait", DurationMS: 1000, TimeoutMS: 5000, MaxAttempts: 1},
		},
		{
			name: "roam",
			step: scenarioStep{
				ID: "roam", Type: "roam_in_area", DurationMS: 1000, TimeoutMS: 5000, MaxAttempts: 1,
				Area: scenarioArea{Type: "radius", Center: point{X: 0, Y: -60, Z: 0}, Radius: 2},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deadline := int64(2000)
			runner, err := newScenarioRunner(scenarioRunnerOptions{
				BotID: "bot-1", BotName: "BotOne", Username: "BotOne", RunID: "run-1",
				Generation: 3, CohortKey: "cohort",
				Scenario:     &scenarioPlan{Key: "cohort", Seed: 7, BotOrdinal: 1, Steps: []scenarioStep{tt.step}},
				RunDeadline:  &deadline,
				Capabilities: &stubScenarioCaps{spawned: true},
			})
			if err != nil {
				t.Fatalf("创建 runner 失败: %v", err)
			}
			if err := runner.start(1000); err != nil {
				t.Fatalf("启动失败: %v", err)
			}
			runner.tick(2025)
			if !runner.isTerminal() || runner.terminalOutcome() != "succeeded" {
				t.Fatalf("到期动作应自然成功，实际 terminal=%v outcome=%s", runner.isTerminal(), runner.terminalOutcome())
			}
			event, ok := runner.completionEvent(2025)
			if !ok || event.Status != "succeeded" {
				t.Fatalf("应生成 succeeded 完成事件: %+v", event)
			}
		})
	}
}

func TestScenarioRunnerDoesNotStartNextStepAfterRunDeadline(t *testing.T) {
	deadline := int64(1150)
	var events []actionEvent
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID: "bot-1", BotName: "BotOne", Username: "BotOne", RunID: "run-1",
		Generation: 3, CohortKey: "cohort",
		Scenario: &scenarioPlan{Key: "cohort", Seed: 7, BotOrdinal: 1, Steps: []scenarioStep{
			{ID: "wait", Type: "wait", DurationMS: 200, TimeoutMS: 5000, MaxAttempts: 1},
			{ID: "next", Type: "send_command", Command: "say should-not-run", TimeoutMS: 5000, MaxAttempts: 1},
		}},
		RunDeadline:  &deadline,
		Capabilities: &stubScenarioCaps{spawned: true},
		EmitActionEvent: func(event actionEvent) {
			events = append(events, event)
		},
		NextActionRunID: func() string { return newRunID() },
	})
	if err != nil {
		t.Fatalf("创建 runner 失败: %v", err)
	}
	if err := runner.start(1000); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	runner.tick(1200)
	if !runner.isTerminal() || runner.terminalOutcome() != "failed" {
		t.Fatalf("超过运行截止时间应终止为 failed: terminal=%v outcome=%s", runner.isTerminal(), runner.terminalOutcome())
	}
	for _, event := range events {
		if event.StepID == "next" {
			t.Fatalf("运行截止后不得启动下一步骤，却收到事件: %+v", event)
		}
	}
	completion, ok := runner.completionEvent(1200)
	if !ok || completion.Status != "failed" || completion.ErrorCode != "ACTION_CANCELLED" {
		t.Fatalf("完成事件应报告运行截止取消: %+v", completion)
	}
}
