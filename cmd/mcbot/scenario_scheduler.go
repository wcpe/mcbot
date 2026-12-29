package main

import (
	"context"
	"time"
)

// runScenario 驱动单个 Bot 的 Scenario V2 状态机，直到自然终态或连接结束。
func (rt *jmRuntime) runScenario(i *jmBotInstance) {
	if i == nil || i.scenario == nil || i.b == nil {
		return
	}
	var deadline *int64
	if i.scenario.RunDeadlineUnixMS > 0 {
		value := i.scenario.RunDeadlineUnixMS
		deadline = &value
	}
	capabilities := newBotScenarioCapabilities(i.b)
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID:        i.cfg.ID,
		BotName:      i.cfg.Name,
		Username:     i.cfg.Username,
		RunID:        i.cfg.SessionID,
		Generation:   i.cfg.Generation,
		CohortKey:    i.cfg.CohortKey,
		Scenario:     i.scenario,
		ResumeStepID: i.cfg.ResumeStepID,
		StageIndex:   i.scenario.StageIndex,
		RoomKey:      i.scenario.RoomKey,
		RunDeadline:  deadline,
		Capabilities: capabilities,
		EmitActionEvent: func(event actionEvent) {
			rt.sink.Action(event)
		},
		ActionFactory: func(step scenarioStep, _ *scenarioActionContext) scenarioAction {
			if step.Type == "legacy_behavior" {
				return newLegacyBehaviorAction(i, step)
			}
			return createScenarioAction(step)
		},
	})
	if err != nil {
		rt.behaviorError(i, err)
		return
	}
	rt.mu.Lock()
	if rt.bots[i.cfg.ID] != i || i.ctx.Err() != nil {
		rt.mu.Unlock()
		return
	}
	i.runner = runner
	i.scenarioFinished = false
	i.current = nil
	rt.mu.Unlock()

	if err := runner.start(time.Now().UnixMilli()); err != nil {
		rt.behaviorError(i, err)
		rt.mu.Lock()
		if rt.bots[i.cfg.ID] == i {
			i.scenarioFinished = true
			i.runner = nil
		}
		rt.mu.Unlock()
		return
	}

	naturalCompletion := runner.drive(i.ctx, i.b.Done(), func() string {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return i.endReason
	})
	// 只有自然终态需要补发事件，避免与停止或断线流程竞争。
	if naturalCompletion {
		if event, ok := runner.completionEvent(time.Now().UnixMilli()); ok {
			rt.sink.Action(event)
		}
	}
	runner.dispose()

	rt.mu.Lock()
	if rt.bots[i.cfg.ID] == i {
		i.scenarioFinished = true
		i.current = nil
		i.runner = nil
	}
	rt.mu.Unlock()
	rt.restoreBehavior(i)
}

// 两个入口共用同一时钟和终止规则。调用方负责启动、提取终态和释放资源。
func (runner *scenarioRunner) drive(ctx context.Context, botDone <-chan struct{}, endReason func() string) bool {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-runner.done:
			return true
		case <-ctx.Done():
			runner.cancel("Bot 已停止", time.Now().UnixMilli())
			return false
		case <-botDone:
			if ctx.Err() != nil {
				runner.cancel("Bot 已停止", time.Now().UnixMilli())
			} else {
				reason := endReason()
				if reason == "" {
					reason = "连接已结束"
				}
				runner.connectionEnded(reason, time.Now().UnixMilli())
			}
			return false
		case now := <-ticker.C:
			runner.tick(now.UnixMilli())
		}
	}
}
