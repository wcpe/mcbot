package main

import (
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
	capabilities := newBotScenarioCapabilities(i)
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

	botDone := i.b.Done()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	naturalCompletion := false
runLoop:
	for {
		select {
		case <-runner.done:
			naturalCompletion = true
			break runLoop
		case <-i.ctx.Done():
			runner.cancel("Bot 已停止", time.Now().UnixMilli())
			break runLoop
		case <-botDone:
			if i.ctx.Err() != nil {
				runner.cancel("Bot 已停止", time.Now().UnixMilli())
			} else {
				rt.mu.Lock()
				reason := i.endReason
				rt.mu.Unlock()
				if reason == "" {
					reason = "连接已结束"
				}
				runner.connectionEnded(reason, time.Now().UnixMilli())
			}
			break runLoop
		case now := <-ticker.C:
			runner.tick(now.UnixMilli())
		}
	}
	// 场景自身走完所有步骤、失败或运行截止时补发合成终态，控制面据此自动收束运行。
	// 收到停止信号或连接断开时已经显式取消，不再补发，避免与停止流程竞争。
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
