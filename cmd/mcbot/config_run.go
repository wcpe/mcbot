package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/version"
)

// 统一分配连接名额，登录、重入、场景和收尾均占用同一个名额。任何成员最终失败时
// 先取消其余连接，再等待已启动的全部成员退出，避免出错后仍有后台任务运行。
func (p *filePlan) execute(parent context.Context, report *configReport) (problem *configError) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(p.TimeoutMS)*time.Millisecond)
	defer cancel()
	registry := version.NewRegistry()
	if _, err := registry.Load(p.Protocol); err != nil {
		return invalidConfig("$.server.protocol", "无法加载游戏协议")
	}
	gates := make([]*groupBarriers, len(p.Groups))
	for i, g := range p.Groups {
		gates[i] = newGroupBarriers(len(g.Usernames))
	}
	slots := make(chan struct{}, p.MaxConcurrent)
	results := make([]configReport, len(p.Schedule))
	var workers sync.WaitGroup
	var once sync.Once
	var failure *configError
	summary := p.newSummary()
	if report != nil {
		report.Summary = summary
	}
	start := time.Now()
	defer func() {
		summary.DurationMS = time.Since(start).Milliseconds()
		if problem != nil {
			summary.ExitCode = 1
		}
	}()
launch:
	for _, slot := range p.Schedule {
		at := start.Add(time.Duration(slot.OffsetMS) * time.Millisecond)
		if !waitLaunch(ctx, time.Until(at)) {
			break
		}
		select {
		case <-ctx.Done():
			break launch
		case slots <- struct{}{}:
		}
		if ctx.Err() != nil {
			<-slots
			break
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			g := &p.Groups[slot.Group]
			member := &summary.Members[slot.Bot-1]
			fail := func(err *configError) {
				if err == nil || ctx.Err() != nil {
					return
				}
				once.Do(func() {
					first := *err
					if len(p.Groups) > 1 && strings.HasPrefix(err.At, "$.scenario") {
						first.At = fmt.Sprintf("$.groups[%d] -> %s", slot.Group, err.At)
					}
					failure = &first
					summary.FailedBot = slot.Bot
					cancel()
				})
			}
			began := time.Now()
			err := g.runMember(ctx, slot, gates[slot.Group], p.Address, p.Protocol, registry, &results[slot.Bot-1], member, fail)
			member.finish(began, err)
			fail(err)
		}()
	}
	workers.Wait()
	// 每名 Bot 只写自己的分支记录，收尾后按声明序号合并，保留各自实际完成顺序。
	if report != nil {
		for _, r := range results {
			n := min(len(r.Branches), 1024-len(report.Branches))
			report.Branches = append(report.Branches, r.Branches[:n]...)
			report.Omitted += r.Omitted + len(r.Branches) - n
		}
	}
	if failure != nil {
		return failure
	}
	return runContextError(ctx)
}

func waitLaunch(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func (p *groupPlan) runMember(ctx context.Context, slot launchSlot, gates *groupBarriers, address string, protocol int32, registry *version.Registry, report *configReport, member *memberSummary, fail func(*configError)) (problem *configError) {
	defer func() {
		if recover() != nil {
			problem = &configError{"PANIC", "$.scenario", "机器人异常已隔离"}
		}
	}()
	for attempt := 0; ctx.Err() == nil; attempt++ {
		member.Generation = int64(attempt + 1)
		b := &bot.Bot{Protocol: protocol, Username: p.Usernames[slot.Member], SharedReg: registry}
		if p.Profile != nil {
			b.ModProfile(*p.Profile)
		}
		if err := b.ConnectContext(ctx, address); err != nil {
			if ctx.Err() != nil {
				return runContextError(ctx)
			}
			code, message, retryable := connectionFailure(err)
			problem = &configError{code, "$.server", message}
			if !retryable {
				return problem
			}
		} else {
			session := gates.join(slot.Member, int64(attempt+1), b.Done())
			problem = p.executeBot(ctx, b, session, report, member, fail)
			if problem == nil || session.committed.Load() || problem.Code != "DISCONNECTED" || member.Main.Status != "not_started" {
				return problem
			}
		}
		if attempt >= p.reconnectAttempts {
			return problem
		}
		delay := p.reconnectDelayMS
		if delay == 0 {
			delay = 250
		}
		if !waitLaunch(ctx, time.Duration(delay)*time.Millisecond) {
			break
		}
	}
	if ctx.Err() != nil {
		return runContextError(ctx)
	}
	return problem
}

func (p *groupPlan) executeBot(ctx context.Context, b *bot.Bot, session *fileSession, report *configReport, member *memberSummary, fail func(*configError)) *configError {
	defer session.leave()
	var inbox *responseInbox
	if len(p.responses) > 0 {
		inbox = newResponseInbox(session.generation)
		inbox.attach(b, p.responses)
	}
	finished := make(chan struct{})
	// 主场景取消后仍需保留连接用于收尾。若写包阻塞或服务端停读，硬截止会打断连接。
	hasFinal := p.cleanup != nil || p.onFailure != nil
	window := sync.OnceValues(func() (context.Context, context.CancelFunc) {
		deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(p.cleanupTimeoutMS)*time.Millisecond)
		force := context.AfterFunc(deadline, b.Close)
		return deadline, func() { force(); cancel() }
	})
	stop := context.AfterFunc(ctx, func() {
		if hasFinal {
			window()
		} else {
			b.Close()
		}
	})
	go func() { defer close(finished); _ = b.Run() }()
	defer func() {
		stop()
		if hasFinal {
			_, release := window()
			release()
		}
		b.Close()
		<-finished
	}()

	caps := newBotScenarioCapabilities(b)
	exec := fileExecution{group: p, session: session, inbox: inbox, report: report, botNumber: member.Bot, member: member, phase: "main", options: scenarioRunnerOptions{
		BotID: b.Username, BotName: b.Username, Username: b.Username, Generation: session.generation, RunID: newRunID(),
		Capabilities: caps,
	}}
	problem := exec.drivePhase(ctx, &p.Scenario)
	if ctx.Err() != nil {
		problem = runContextError(ctx)
	}
	if problem != nil && problem.Code == "DISCONNECTED" && !session.committed.Load() && member.Generation <= int64(p.reconnectAttempts) {
		return problem
	}
	member.Main.finish(problem)
	// 首个错误先停止其余成员的主场景，任何清理错误都不能抢先替换它。
	fail(problem)
	if !hasFinal {
		return problem
	}
	deadline, _ := window()
	return exec.finalize(deadline, problem)
}

func runContextError(ctx context.Context) *configError {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return &configError{"RUN_TIMEOUT", "$.run.timeoutMs", "场景总时间已用完"}
	case context.Canceled:
		return &configError{"RUN_CANCELLED", "$", "场景已停止"}
	}
	return nil
}

func (exec *fileExecution) drivePhase(ctx context.Context, plan *scenarioPlan) *configError {
	exec.options.Stopped = func() bool { return ctx.Err() != nil || !exec.session.connected() }
	runner, err := exec.runner(plan)
	if err != nil {
		return &configError{"SCENARIO_ERROR", "$.scenario", "场景创建失败"}
	}
	defer runner.dispose()
	if err := runner.start(time.Now().UnixMilli()); err != nil {
		return &configError{"SCENARIO_ERROR", "$.scenario", "场景启动失败"}
	}
	disconnected := &configError{"DISCONNECTED", "$.server", "场景执行期间连接中断"}
	if !runner.drive(ctx, exec.session.done, exec.options.Capabilities.connectionEndReason) {
		return disconnected
	}
	if runner.terminalOutcome() == "cancelled" {
		return disconnected
	}
	if runner.terminalOutcome() != "succeeded" {
		at := exec.failureAt
		if at == "" {
			at = exec.group.Sources[runner.currentStepID()]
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
		case <-exec.session.done:
			return disconnected
		}
	}
	return nil
}
