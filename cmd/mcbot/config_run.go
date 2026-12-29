package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/version"
)

// v1 明确按文件顺序串行执行。登录、步骤和组间切换共用一个总时限。
func (p *filePlan) execute(parent context.Context, report *configReport) *configError {
	botNumber := 0
	ctx, cancel := context.WithTimeout(parent, time.Duration(p.TimeoutMS)*time.Millisecond)
	defer cancel()
	registry := version.NewRegistry()
	for i := range p.Groups {
		group := &p.Groups[i]
		for _, user := range group.Usernames {
			botNumber++
			var problem *configError
			if ctx.Err() == nil {
				b := &bot.Bot{Protocol: p.Protocol, Username: user, SharedReg: registry}
				if group.Profile != nil {
					b.ModProfile(*group.Profile)
				}
				problem = group.executeBot(ctx, b, p.Address, report, botNumber)
			}
			switch ctx.Err() {
			case context.DeadlineExceeded:
				return &configError{"RUN_TIMEOUT", "$.run.timeoutMs", "场景总时间已用完"}
			case context.Canceled:
				return &configError{"RUN_CANCELLED", "$", "场景已停止"}
			}
			if problem != nil {
				if len(p.Groups) > 1 && strings.HasPrefix(problem.At, "$.scenario") {
					problem.At = fmt.Sprintf("$.groups[%d] -> %s", i, problem.At)
				}
				return problem
			}
		}
	}
	return nil
}

func (p *groupPlan) executeBot(ctx context.Context, b *bot.Bot, address string, report *configReport, botNumber int) (problem *configError) {
	// 与旧 CLI 一样在每个 Bot 边界隔离异常，不向输出传递连接或动作原文。
	defer func() {
		if recover() != nil {
			problem = &configError{"PANIC", "$.scenario", "机器人异常已隔离"}
		}
	}()
	if err := b.ConnectContext(ctx, address); err != nil {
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
	exec := fileExecution{group: p, report: report, botNumber: botNumber, options: scenarioRunnerOptions{
		BotID: b.Username, BotName: b.Username, Username: b.Username, Generation: 1, RunID: newRunID(),
		Capabilities: caps, Stopped: func() bool {
			select {
			case <-b.Done():
				return true
			default:
				return ctx.Err() != nil
			}
		},
	}}
	runner, err := exec.runner(&p.Scenario)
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
		at := exec.failureAt
		if at == "" {
			at = p.Sources[runner.currentStepID()]
		}
		if at == "" {
			at = "$.scenario"
		}
		// 服务端消息可能包含地址、玩家名和命令参数。只返回场景引擎的错误类别。
		event, _ := runner.completionEvent(time.Now().UnixMilli())
		return &configError{event.ErrorCode, at, "场景步骤执行失败"}
	}
	// 本地收尾不构成服务端确认，业务结果仍以服务端观察为准。
	if remaining := time.Until(exec.closeAfter); remaining > 0 {
		select {
		case <-time.After(remaining):
		case <-ctx.Done():
		case <-b.Done():
			return disconnected
		}
	}
	return nil
}
