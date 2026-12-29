package main

import (
	"context"
	"fmt"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/version"
)

// v1 明确按文件顺序串行执行。登录、步骤和组间切换共用一个总时限。
func (p *filePlan) execute(parent context.Context) *configError {
	ctx, cancel := context.WithTimeout(parent, time.Duration(p.TimeoutMS)*time.Millisecond)
	defer cancel()
	registry := version.NewRegistry()
	for _, group := range p.Groups {
		for _, user := range group.Usernames {
			var problem *configError
			if ctx.Err() == nil {
				b := &bot.Bot{Protocol: p.Protocol, Username: user, SharedReg: registry}
				if p.Profile != nil {
					b.ModProfile(*p.Profile)
				}
				problem = p.executeBot(ctx, b)
			}
			switch ctx.Err() {
			case context.DeadlineExceeded:
				return &configError{"RUN_TIMEOUT", "$.run.timeoutMs", "场景总时间已用完"}
			case context.Canceled:
				return &configError{"RUN_CANCELLED", "$", "场景已停止"}
			}
			if problem != nil {
				return problem
			}
		}
	}
	return nil
}

func (p *filePlan) executeBot(ctx context.Context, b *bot.Bot) (problem *configError) {
	// 与旧 CLI 一样在每个 Bot 边界隔离异常，不向输出传递连接或动作原文。
	defer func() {
		if recover() != nil {
			problem = &configError{"PANIC", "$.scenario", "机器人异常已隔离"}
		}
	}()
	if err := b.ConnectContext(ctx, p.Address); err != nil {
		code, message, _ := connectionFailure(err)
		return &configError{code, "$.server", message}
	}
	stop := context.AfterFunc(ctx, b.Close)
	go b.Run()
	defer func() {
		stop()
		b.Close()
		<-b.Done()
	}()

	caps := newBotScenarioCapabilities(b)
	var closeAfter time.Time
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID: b.Username, BotName: b.Username, Username: b.Username, Generation: 1, RunID: newRunID(),
		CohortKey: p.Scenario.Key, Scenario: &p.Scenario, Capabilities: caps,
		// WORKAROUND: mcproto 异步写包。给发送留一个调度周期，move_to 还要先经过
		// 20 Hz 物理循环。按实际动作完成时间计，后续短步骤不能缩短已有等待。
		EmitActionEvent: func(event actionEvent) {
			if event.Status != "succeeded" {
				return
			}
			step := p.Scenario.Steps[p.Scenario.index[event.StepID]]
			if step.Type != "bot_op" && step.Type != "send_command" {
				return
			}
			delay := 25 * time.Millisecond
			if step.Op == bot.ActionMoveTo {
				delay += 50 * time.Millisecond
			}
			if end := time.Now().Add(delay); end.After(closeAfter) {
				closeAfter = end
			}
		},
	})
	if err != nil {
		return &configError{"SCENARIO_ERROR", "$.scenario", "场景创建失败"}
	}
	defer runner.dispose()
	if err := runner.start(time.Now().UnixMilli()); err != nil {
		return &configError{"SCENARIO_ERROR", "$.scenario", "场景启动失败"}
	}
	disconnected := &configError{"DISCONNECTED", "$.server", "场景执行期间连接中断"}
	if !runner.drive(ctx, b.Done(), caps.connectionEndReason) {
		return disconnected
	}
	if runner.terminalOutcome() != "succeeded" {
		at := fmt.Sprintf("$.scenario.steps[%d]", p.Scenario.index[runner.currentStepID()])
		// 服务端消息可能包含地址、玩家名和命令参数。只返回场景引擎的错误类别。
		event, _ := runner.completionEvent(time.Now().UnixMilli())
		return &configError{event.ErrorCode, at, "场景步骤执行失败"}
	}
	// 本地收尾不构成服务端确认，业务结果仍以服务端观察为准。
	if remaining := time.Until(closeAfter); remaining > 0 {
		select {
		case <-time.After(remaining):
		case <-ctx.Done():
		case <-b.Done():
			return disconnected
		}
	}
	return nil
}
