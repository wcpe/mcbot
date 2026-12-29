package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/mcbot/bot"
)

// 子计划沿用顶层时钟、能力和取消检查。所有分支都在同一个 drive 调用栈内运行。
type fileExecution struct {
	group        *groupPlan
	session      *fileSession
	options      scenarioRunnerOptions
	report       *configReport
	botNumber    int
	failureAt    string
	closeAfter   time.Time
	inbox        *responseInbox
	captured     fileVariables
	member       *memberSummary
	phase        string
	sentRequests map[string]bool
}

func (e *fileExecution) runner(plan *scenarioPlan) (*scenarioRunner, error) {
	return e.runnerAt(plan, "")
}

func (e *fileExecution) runnerAt(plan *scenarioPlan, iteration string) (*scenarioRunner, error) {
	opts := e.options
	// 多个成员共享不可变的步骤和索引，序号只写入当前执行副本。
	local := *plan
	if e.session != nil {
		local.BotOrdinal = int64(e.session.member)
	}
	opts.Scenario = &local
	opts.CohortKey = plan.Key
	opts.EmitActionEvent = func(event actionEvent) {
		step := plan.Steps[plan.index[event.StepID]]
		e.recordAttempt(event, step)
		if event.Status == "timed_out" && event.Attempt < int64(step.MaxAttempts) {
			return
		}
		if event.Status == "failed" || event.Status == "timed_out" {
			if e.failureAt == "" {
				e.failureAt = e.group.Sources[event.StepID]
			}
		}
		if event.Status != "succeeded" {
			return
		}
		if step.Type != "bot_op" && step.Type != "send_command" {
			return
		}
		if e.session != nil {
			e.session.committed.Store(true)
		}
		// WORKAROUND: mcproto 异步写包，短分支完成或汇合后仍须给最近的发送和物理更新留出时间。
		delay := 25 * time.Millisecond
		if step.Op == bot.ActionMoveTo {
			delay += 50 * time.Millisecond
		}
		if end := time.Now().Add(delay); end.After(e.closeAfter) {
			e.closeAfter = end
		}
	}
	opts.ActionFactory = func(step scenarioStep, ctx *scenarioActionContext) scenarioAction {
		if response := e.group.responses[step.ID]; response != nil {
			return &responseAction{exec: e, plan: response}
		}
		if binding := e.group.bindings[step.ID]; binding != nil {
			bound, problem := binding.bind(e.captured)
			if problem != nil {
				return &bindingFailure{exec: e, field: strings.TrimPrefix(problem.At, "$")}
			}
			bound.ID = step.ID
			ctx.Step = bound
			return createScenarioAction(bound)
		}
		if control := e.group.controls[step.ID]; control != nil {
			return &controlAction{plan: control, exec: e, at: e.group.Sources[step.ID], iteration: iteration}
		}
		if step.Type == "barrier" {
			return &fileBarrierAction{session: e.session, id: barrierRoundID{step.Key, step.ID, iteration}, required: e.group.barriers[step.ID]}
		}
		return createScenarioAction(step)
	}
	return newScenarioRunner(opts)
}

type branchOutcome struct {
	Bot    int    `json:"bot"`
	At     string `json:"at"`
	Status string `json:"status"`
}

type activeBranch struct {
	index  int
	runner *scenarioRunner
}

type controlAction struct {
	plan      *controlPlan
	exec      *fileExecution
	at        string
	iteration string
	active    []activeBranch
	next      int
	total     int
	now       int64
	stopped   bool
}

func (a *controlAction) start(ctx *scenarioActionContext) scenarioActionResult {
	a.total = len(a.plan.branches)
	switch a.plan.kind {
	case "if":
		condition := a.plan.condition
		matched := condition.evaluate(ctx.Capabilities)
		if condition.dynamic {
			value, ok := a.exec.captured[condition.Var]
			if !ok {
				return actionFailed("RESPONSE_MISSING", "条件依赖的响应尚未捕获", nil)
			}
			matched = value == condition.expected
		}
		if !matched {
			a.next = 1
		}
		a.total = a.next + 1
		if len(a.plan.branches[a.next].Steps) == 0 {
			return actionSucceeded(nil)
		}
	case "repeat":
		a.total = a.plan.count
	}
	return a.tick(ctx, ctx.StartedAt)
}

func (a *controlAction) record(i int, status string) {
	report := a.exec.report
	if report == nil || a.plan.kind != "parallel" {
		return
	}
	if len(report.Branches) >= 1024 {
		report.Omitted++
		return
	}
	report.Branches = append(report.Branches, branchOutcome{a.exec.botNumber, fmt.Sprintf("%s.branches[%d]", a.at, i), status})
}

// 一拍先按声明顺序推进存量分支，再按空余名额启动后续分支。
// 碰到第一个失败立即停止推进，其余分支即使在同一拍到期也不能继续发包。
func (a *controlAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	a.now = now
	if a.stopped || ctx.CancelToken.cancelled {
		return actionFailed("ACTION_CANCELLED", "控制步骤已取消", nil)
	}
	for i := 0; i < len(a.active); {
		child := a.active[i].runner
		child.tick(now)
		if !child.isTerminal() {
			i++
			continue
		}
		if failed := a.finish(i); failed != nil {
			return *failed
		}
	}
	for a.next < a.total && len(a.active) < a.plan.limit {
		if a.exec.options.Stopped != nil && a.exec.options.Stopped() {
			a.stop()
			return actionFailed("ACTION_CANCELLED", "场景已停止", nil)
		}
		i := a.next
		index := i
		iteration := a.iteration
		if a.plan.kind == "repeat" {
			index = 0
			// 按结构编号，某个成员跳过一轮也不会把下一轮当成上一次到达。
			iteration += "/" + strconv.Itoa(i)
		}
		child, err := a.exec.runnerAt(&a.plan.branches[index], iteration)
		if err != nil {
			return actionFailed("SCENARIO_ERROR", "无法创建子场景", nil)
		}
		a.next++
		a.active = append(a.active, activeBranch{i, child})
		if err := child.start(now); err != nil {
			return actionFailed("SCENARIO_ERROR", "无法启动子场景", nil)
		}
		if child.isTerminal() {
			if failed := a.finish(len(a.active) - 1); failed != nil {
				return *failed
			}
		}
		// 即时动作的重复也要交还控制权，让下一拍先处理取消和父级超时。
		if a.plan.kind == "repeat" {
			break
		}
	}
	if len(a.active) == 0 && a.next == a.total {
		return actionSucceeded(nil)
	}
	return actionRunning(nil, "")
}

func (a *controlAction) finish(i int) *scenarioActionResult {
	branch := a.active[i]
	a.active = append(a.active[:i], a.active[i+1:]...)
	event, _ := branch.runner.completionEvent(a.now)
	branch.runner.dispose()
	a.record(branch.index, event.Status)
	if event.Status == "succeeded" {
		return nil
	}
	a.stop()
	result := actionFailed(event.ErrorCode, "子步骤执行失败", nil)
	return &result
}

func (a *controlAction) stop() {
	if a.stopped {
		return
	}
	a.stopped = true
	for _, branch := range a.active {
		branch.runner.cancel("父步骤已停止", a.now)
		branch.runner.dispose()
		a.record(branch.index, "cancelled")
	}
	a.active = nil
	if a.plan.kind == "parallel" {
		for i := a.next; i < a.total; i++ {
			a.record(i, "skipped")
		}
	}
}

func (a *controlAction) cancel(*scenarioActionContext, string) { a.stop() }
func (a *controlAction) dispose()                              { a.stop() }
