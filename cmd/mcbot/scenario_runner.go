package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxScenarioResultBytes  = 16 * 1024
	maxSignalHistory        = 1000
	maxTerminalHistory      = 100
	maxActiveSignalIDs      = 36000
	maxSignalActionsPerCall = 100
	// scenarioCompleteStepID 是场景自然结束后补发的合成终态步骤标识。
	// mcbot 只负责报告场景自身已收束，是否停止 Bot 由控制面决定。
	scenarioCompleteStepID = "__scenario_complete__"
)

type scenarioEntity struct {
	ID          int32
	Kind        string
	Type        string
	Name        string
	Health      float32
	HealthKnown bool
	Dead        bool
	Position    point
	// HurtCount 客户端观测到的受击动画累计次数（玩家目标唯一的伤害证据）。
	HurtCount int
}

// scenarioHealthReporter 可选能力：动作结果附带自身生命观测量。
type scenarioHealthReporter interface {
	health() (float32, bool)
}

type scenarioPathfinderGoal struct {
	Position point
	Radius   float64
}

type scenarioPathfinderResult struct {
	Status  string
	Message string
}

type scenarioPathfinderEvents struct {
	GoalReached int64
	PathFailed  int64
}

type scenarioCapabilities interface {
	now() int64
	isSpawned() bool
	connectionEndReason() string
	getPosition() (point, bool)
	setPathfinderGoal(scenarioPathfinderGoal) scenarioPathfinderResult
	clearPathfinderGoal()
	pathfinderEvents() scenarioPathfinderEvents
	entities() []scenarioEntity
	attack(int32) bool
	isDead() bool
	respawn()
	spawnEventSeq() int64
	chat(string) error
}

type scenarioCapabilityTicker interface {
	tickCapabilities(now int64)
}

type scenarioConnectionReasonSetter interface {
	setConnectionEndReason(reason string)
}

type scenarioCancelToken struct {
	cancelled bool
	reason    string
}

type scenarioActionContext struct {
	BotID        string
	BotName      string
	Username     string
	RunID        string
	Generation   int64
	CohortKey    string
	StageIndex   int
	Step         scenarioStep
	Attempt      int
	ActionRunID  string
	StartedAt    int64
	Deadline     int64
	RunDeadline  *int64
	Seed         int64
	BotOrdinal   int64
	CancelToken  *scenarioCancelToken
	Capabilities scenarioCapabilities

	CurrentCorrelationToken func() string
	EnsureCorrelationToken  func() string
	NewCorrelationToken     func() string
	LockedEntityID          func() (int32, bool)
	SetLockedEntityID       func(int32)
	TemplateVariables       func() map[string]string
}

func (c *scenarioActionContext) currentCorrelationToken() string {
	if c.CurrentCorrelationToken != nil {
		return c.CurrentCorrelationToken()
	}
	return ""
}

func (c *scenarioActionContext) ensureCorrelationToken() string {
	if c.EnsureCorrelationToken != nil {
		return c.EnsureCorrelationToken()
	}
	return c.currentCorrelationToken()
}

func (c *scenarioActionContext) newCorrelationToken() string {
	if c.NewCorrelationToken != nil {
		return c.NewCorrelationToken()
	}
	return ""
}

func (c *scenarioActionContext) lockedEntityID() (int32, bool) {
	if c.LockedEntityID != nil {
		return c.LockedEntityID()
	}
	return 0, false
}

func (c *scenarioActionContext) setLockedEntityID(id int32, set bool) {
	if c.SetLockedEntityID != nil {
		if set {
			c.SetLockedEntityID(id)
		} else {
			c.SetLockedEntityID(-1)
		}
	}
}

func (c *scenarioActionContext) templateVariables() map[string]string {
	if c.TemplateVariables != nil {
		return c.TemplateVariables()
	}
	return map[string]string{}
}

type scenarioActionResult struct {
	State            string
	ErrorCode        string
	Message          string
	Result           any
	CorrelationToken string
	SignalAccepted   bool
	JumpToStepID     string
	// 仅允许截止前收到的帧完成解码，父层和整次运行的截止时间仍然生效。
	pendingResponse bool
}

type scenarioAction interface {
	start(*scenarioActionContext) scenarioActionResult
	tick(*scenarioActionContext, int64) scenarioActionResult
	cancel(*scenarioActionContext, string)
	dispose()
}

type scenarioSignalAction interface {
	signal(*scenarioActionContext, actionSignal) scenarioActionResult
}

type scenarioActionFactory func(scenarioStep, *scenarioActionContext) scenarioAction

type scenarioRunnerOptions struct {
	BotID           string
	BotName         string
	Username        string
	RunID           string
	Generation      int64
	CohortKey       string
	Scenario        *scenarioPlan
	ResumeStepID    string
	StageIndex      int
	RoomKey         string
	RunDeadline     *int64
	Capabilities    scenarioCapabilities
	EmitActionEvent func(actionEvent)
	ActionFactory   scenarioActionFactory
	NextActionRunID func() string
	// 文件入口可能在一次时钟推进中串联多个即时动作，每次开始前重新检查外部取消。
	Stopped func() bool
}

type runningAction struct {
	step    scenarioStep
	context *scenarioActionContext
	action  scenarioAction
}

type terminalAttempt struct {
	BotID            string
	RunID            string
	Generation       int64
	ActionRunID      string
	Step             scenarioStep
	CorrelationToken string
}

type scenarioRunner struct {
	mu      sync.Mutex
	options scenarioRunnerOptions
	runtime *scenarioPlan
	factory scenarioActionFactory
	nextRun func() string
	emit    func(actionEvent)

	signalHistory   map[string]signalReceipt
	signalOrder     []string
	activeSignalIDs map[string]bool
	terminalHistory map[string]terminalAttempt
	terminalOrder   []string

	current          *runningAction
	stepIndex        int
	attempt          int
	retryAt          int64
	retryPending     bool
	correlationToken string
	lockedEntity     int32
	lockedEntitySet  bool
	rejoinCounts     map[string]int
	cancelToken      *scenarioCancelToken
	connEndedReason  string

	started   bool
	startedAt int64
	terminal  bool
	outcome   string
	disposed  bool
	done      chan struct{}

	lastErrorCode    string
	lastErrorMessage string
}

func newScenarioRunner(options scenarioRunnerOptions) (*scenarioRunner, error) {
	if options.Scenario == nil {
		return nil, fmt.Errorf("缺少场景定义")
	}
	if options.Capabilities == nil {
		return nil, fmt.Errorf("缺少场景能力适配")
	}
	if options.Scenario.Key != options.CohortKey {
		return nil, fmt.Errorf("Scenario cohortKey 与 assignment 不匹配")
	}
	if options.StageIndex == 0 && options.Scenario.StageIndex != 0 {
		options.StageIndex = options.Scenario.StageIndex
	}
	if options.RoomKey == "" {
		options.RoomKey = options.Scenario.RoomKey
	}
	factory := options.ActionFactory
	if factory == nil {
		factory = func(step scenarioStep, ctx *scenarioActionContext) scenarioAction {
			return createScenarioAction(step)
		}
	}
	next := options.NextActionRunID
	if next == nil {
		next = newRunID
	}
	return &scenarioRunner{
		options:         options,
		runtime:         options.Scenario,
		factory:         factory,
		nextRun:         next,
		emit:            options.EmitActionEvent,
		signalHistory:   map[string]signalReceipt{},
		activeSignalIDs: map[string]bool{},
		terminalHistory: map[string]terminalAttempt{},
		rejoinCounts:    map[string]int{},
		cancelToken:     &scenarioCancelToken{},
		done:            make(chan struct{}),
	}, nil
}

func (r *scenarioRunner) currentStepID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil {
		return r.current.step.ID
	}
	if r.stepIndex >= 0 && r.stepIndex < len(r.runtime.Steps) {
		return r.runtime.Steps[r.stepIndex].ID
	}
	return ""
}

func (r *scenarioRunner) currentStepIDLocked() string {
	if r.current != nil {
		return r.current.step.ID
	}
	if r.stepIndex >= 0 && r.stepIndex < len(r.runtime.Steps) {
		return r.runtime.Steps[r.stepIndex].ID
	}
	return ""
}

func (r *scenarioRunner) isTerminal() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.terminal
}

func (r *scenarioRunner) terminalOutcome() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.outcome
}

func (r *scenarioRunner) start(now int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startLocked(now)
}

func (r *scenarioRunner) startLocked(now int64) error {
	if r.started || r.disposed {
		return nil
	}
	r.started = true
	r.startedAt = now
	index, rejected, err := r.resolveResumeLocked()
	if err != nil {
		return err
	}
	r.stepIndex = index
	if rejected {
		r.rejectResumeLocked(now)
		return nil
	}
	if r.current == nil && r.runDeadlineReachedLocked(now) {
		r.attempt = 1
		r.createCurrentLocked(now)
		r.timeoutAttemptLocked(now)
		return nil
	}
	r.startAttemptLocked(now)
	return nil
}

func (r *scenarioRunner) resolveResumeLocked() (int, bool, error) {
	if r.options.ResumeStepID == "" {
		return 0, false, nil
	}
	index := -1
	for i := range r.runtime.Steps {
		if r.runtime.Steps[i].ID == r.options.ResumeStepID {
			index = i
			break
		}
	}
	if index < 0 {
		return 0, false, fmt.Errorf("resumeStepId 不存在于 Scenario JSON")
	}
	policy := r.runtime.Steps[index].ResumePolicy
	if policy == "restart_scenario" {
		return 0, false, nil
	}
	return index, policy == "fail", nil
}

func (r *scenarioRunner) rejectResumeLocked(now int64) {
	r.createCurrentLocked(now)
	if r.current == nil {
		return
	}
	r.emitLocked("running", scenarioActionResult{}, now)
	r.completeAttemptLocked("failed", scenarioActionResult{
		State: "failed", ErrorCode: "ACTION_INTERNAL_ERROR", Message: "resumePolicy=fail 拒绝恢复动作",
	}, now)
}

func (r *scenarioRunner) tick(now int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tickLocked(now)
}

func (r *scenarioRunner) tickLocked(now int64) {
	if !r.started || r.terminal || r.disposed {
		return
	}
	if r.options.Stopped != nil && r.options.Stopped() {
		r.cancelLocked("场景已停止", now)
		return
	}
	if r.current != nil && r.runDeadlineReachedLocked(now) && !canSettleIntrinsicDuration(r.current, now) {
		r.timeoutAttemptLocked(now)
		return
	}
	if r.current == nil && r.runDeadlineReachedLocked(now) {
		r.expireRunLocked(now)
		return
	}
	if r.current == nil {
		if r.retryPending && now >= r.retryAt {
			r.startAttemptLocked(now)
		}
		return
	}
	attempt := r.current
	stepDeadlineReached := now >= attempt.context.Deadline
	if stepDeadlineReached && !canResolveAtDeadline(attempt, now) && !canSettleIntrinsicDuration(attempt, now) {
		r.timeoutAttemptLocked(now)
		return
	}
	if ticker, ok := attempt.context.Capabilities.(scenarioCapabilityTicker); ok {
		ticker.tickCapabilities(now)
	}
	result := r.callActionLocked(func() scenarioActionResult {
		return attempt.action.tick(attempt.context, now)
	})
	if r.current != attempt || r.cancelToken.cancelled {
		return
	}
	if result.State != "running" {
		if isBarrierTimeout(attempt, result) {
			r.timeoutAttemptLocked(now)
		} else {
			r.completeAttemptLocked(result.State, result, now)
		}
		return
	}
	if (stepDeadlineReached && !result.pendingResponse) || r.runDeadlineReachedLocked(now) {
		r.timeoutAttemptLocked(now)
	}
}

func (r *scenarioRunner) markTerminalLocked(outcome string) {
	if r.terminal {
		return
	}
	r.terminal = true
	r.outcome = outcome
	close(r.done)
}

func (r *scenarioRunner) startAttemptLocked(now int64) {
	if r.options.Stopped != nil && r.options.Stopped() {
		r.cancelLocked("场景已停止", now)
		return
	}
	if r.terminal || r.disposed || r.stepIndex >= len(r.runtime.Steps) {
		if r.stepIndex >= len(r.runtime.Steps) {
			r.markTerminalLocked("succeeded")
		} else {
			r.markTerminalLocked("failed")
		}
		return
	}
	r.retryPending = false
	if r.runDeadlineReachedLocked(now) {
		r.expireRunLocked(now)
		return
	}
	r.attempt++
	r.createCurrentLocked(now)
	if r.current == nil {
		return
	}
	current := r.current
	result := r.callActionLocked(func() scenarioActionResult {
		return current.action.start(current.context)
	})
	if r.current != current || r.cancelToken.cancelled {
		return
	}
	r.emitLocked("running", result, now)
	if result.State != "running" {
		r.completeAttemptLocked(result.State, result, now)
	}
}

func (r *scenarioRunner) createCurrentLocked(now int64) {
	if r.stepIndex < 0 || r.stepIndex >= len(r.runtime.Steps) {
		return
	}
	step := r.runtime.Steps[r.stepIndex]
	actionRunID := r.nextRun()
	ctx := &scenarioActionContext{
		BotID:        r.options.BotID,
		BotName:      r.options.BotName,
		Username:     r.options.Username,
		RunID:        r.options.RunID,
		Generation:   r.options.Generation,
		CohortKey:    r.options.CohortKey,
		StageIndex:   r.options.StageIndex,
		Step:         step,
		Attempt:      r.attempt,
		ActionRunID:  actionRunID,
		StartedAt:    now,
		Deadline:     now + step.TimeoutMS,
		RunDeadline:  r.options.RunDeadline,
		Seed:         r.runtime.Seed,
		BotOrdinal:   r.runtime.BotOrdinal,
		CancelToken:  r.cancelToken,
		Capabilities: r.options.Capabilities,
	}
	ctx.CurrentCorrelationToken = func() string { return r.correlationToken }
	ctx.EnsureCorrelationToken = func() string { return r.ensureCorrelationTokenLocked() }
	ctx.NewCorrelationToken = func() string { return r.newCorrelationTokenLocked() }
	ctx.LockedEntityID = func() (int32, bool) { return r.lockedEntity, r.lockedEntitySet }
	ctx.SetLockedEntityID = func(id int32) {
		if id < 0 {
			r.lockedEntity, r.lockedEntitySet = 0, false
			return
		}
		r.lockedEntity, r.lockedEntitySet = id, true
	}
	ctx.TemplateVariables = func() map[string]string {
		return map[string]string{
			"botName":          r.options.BotName,
			"botUuid":          r.options.BotID,
			"runId":            r.options.RunID,
			"cohortKey":        r.options.CohortKey,
			"correlationToken": r.correlationToken,
			"roomKey":          r.options.RoomKey,
		}
	}
	ctx.ensureCorrelationToken()
	action := r.factory(step, ctx)
	r.current = &runningAction{step: step, context: ctx, action: action}
}

func (r *scenarioRunner) completeAttemptLocked(status string, result scenarioActionResult, now int64) {
	if r.current == nil {
		return
	}
	step := r.current.step
	effectiveStatus, effectiveResult, jumpIndex, hasJump := r.validateJumpLocked(step, status, result)
	r.emitLocked(effectiveStatus, effectiveResult, now)
	r.rememberTerminalLocked(r.current)
	r.cleanupCurrentLocked()
	if r.cancelToken.cancelled {
		return
	}
	// 文件请求只重试等待超时。绑定、解码和提交错误均不能证明服务端未执行请求。
	if effectiveStatus != "succeeded" && step.Type != "wait_response" && r.attempt < step.MaxAttempts && result.JumpToStepID == "" {
		r.retryAt = now + step.RetryBackoffMS
		r.retryPending = true
		return
	}
	if effectiveStatus != "succeeded" {
		r.recordFailureLocked(effectiveResult.ErrorCode, effectiveResult.Message)
		r.markTerminalLocked("failed")
		return
	}
	if hasJump {
		r.stepIndex = jumpIndex
	} else {
		r.stepIndex++
	}
	r.attempt = 0
	if r.stepIndex >= len(r.runtime.Steps) {
		r.markTerminalLocked("succeeded")
		return
	}
	r.startAttemptLocked(now)
}

func (r *scenarioRunner) validateJumpLocked(step scenarioStep, status string, result scenarioActionResult) (string, scenarioActionResult, int, bool) {
	if status != "succeeded" || result.JumpToStepID == "" {
		return status, result, 0, false
	}
	jumpIndex := -1
	for i := range r.runtime.Steps {
		if r.runtime.Steps[i].ID == result.JumpToStepID {
			jumpIndex = i
			break
		}
	}
	if jumpIndex < 0 {
		return "failed", scenarioActionResult{State: "failed", ErrorCode: "ACTION_INTERNAL_ERROR", Message: "重生入口 step 不存在"}, 0, false
	}
	count := r.rejoinCounts[step.ID]
	if count >= step.MaxAttempts {
		return "failed", scenarioActionResult{State: "failed", ErrorCode: "ACTION_INTERNAL_ERROR", Message: "重生重进次数达到上限"}, 0, false
	}
	r.rejoinCounts[step.ID] = count + 1
	return status, result, jumpIndex, true
}

func (r *scenarioRunner) runDeadlineReachedLocked(now int64) bool {
	return r.options.RunDeadline != nil && now >= *r.options.RunDeadline
}

func (r *scenarioRunner) deadlineReachedLocked(now int64) bool {
	return r.runDeadlineReachedLocked(now) || r.current != nil && now >= r.current.context.Deadline
}

func (r *scenarioRunner) expireRunLocked(now int64) {
	r.cancelToken.cancelled = true
	r.cancelToken.reason = "运行总截止时间已到"
	if r.current != nil {
		current := r.current
		r.ignoreActionErrorsLocked(func() {
			current.action.cancel(current.context, r.cancelToken.reason)
		})
		r.emitLocked("cancelled", scenarioActionResult{
			State: "failed", ErrorCode: "ACTION_CANCELLED", Message: r.cancelToken.reason,
		}, now)
		r.rememberTerminalLocked(r.current)
		r.cleanupCurrentLocked()
	}
	r.recordFailureLocked("ACTION_CANCELLED", r.cancelToken.reason)
	r.retryPending = false
	r.markTerminalLocked("failed")
}

func (r *scenarioRunner) timeoutAttemptLocked(now int64) {
	if r.current == nil {
		return
	}
	errorCode := timeoutErrorCode(r.current.step.Type)
	r.emitLocked("timed_out", scenarioActionResult{
		State: "failed", ErrorCode: errorCode, Message: "动作执行超时",
	}, now)
	r.rememberTerminalLocked(r.current)
	step := r.current.step
	r.cleanupCurrentLocked()
	if !r.runDeadlineReachedLocked(now) && r.attempt < step.MaxAttempts {
		r.retryAt = now + step.RetryBackoffMS
		r.retryPending = true
	} else {
		r.recordFailureLocked(errorCode, "动作执行超时")
		r.markTerminalLocked("failed")
	}
}

func (r *scenarioRunner) cancel(reason string, now int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelLocked(reason, now)
}

func (r *scenarioRunner) cancelLocked(reason string, now int64) {
	if r.terminal || r.disposed {
		return
	}
	r.cancelToken.cancelled = true
	r.cancelToken.reason = reason
	r.recordFailureLocked("ACTION_CANCELLED", reason)
	if r.current != nil {
		current := r.current
		r.ignoreActionErrorsLocked(func() {
			current.action.cancel(current.context, reason)
		})
		r.emitLocked("cancelled", scenarioActionResult{
			State: "failed", ErrorCode: "ACTION_CANCELLED", Message: reason,
		}, now)
		r.rememberTerminalLocked(r.current)
		r.cleanupCurrentLocked()
	}
	r.retryPending = false
	r.markTerminalLocked("cancelled")
}

func (r *scenarioRunner) recordFailureLocked(errorCode, message string) {
	if errorCode != "" {
		r.lastErrorCode = errorCode
	}
	if message != "" {
		r.lastErrorMessage = message
	}
}

// completionEvent 把 runner 的终态转换成一条可供控制面幂等消费的合成动作事件。
// 只在自然结束（全部步骤完成、失败或运行截止）时由调用方补发，停止/断线路径不补发，
// 避免与停止流程竞争并污染终态代际。
func (r *scenarioRunner) completionEvent(now int64) (actionEvent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.terminal || r.disposed {
		return actionEvent{}, false
	}
	status := "failed"
	errorCode := r.lastErrorCode
	message := r.lastErrorMessage
	switch r.outcome {
	case "succeeded":
		status = "succeeded"
		errorCode = ""
		message = ""
	case "cancelled":
		status = "cancelled"
		errorCode = "ACTION_CANCELLED"
		if message == "" {
			message = r.cancelToken.reason
		}
	default:
		if errorCode == "" {
			errorCode = "ACTION_INTERNAL_ERROR"
		}
		if message == "" {
			message = "场景执行失败"
		}
	}
	token := r.correlationToken
	if token == "" {
		token = newRunID()
	}
	completedSteps := r.stepIndex
	if completedSteps > len(r.runtime.Steps) {
		completedSteps = len(r.runtime.Steps)
	}
	duration := int64(0)
	if r.startedAt > 0 && now > r.startedAt {
		duration = now - r.startedAt
	}
	result := map[string]any{
		"scenarioComplete": true,
		"outcome":          r.outcome,
		"completedSteps":   completedSteps,
		"totalSteps":       len(r.runtime.Steps),
	}
	if r.outcome != "succeeded" {
		result["errorCode"] = errorCode
		result["message"] = message
	}
	return actionEvent{
		BotID:            r.options.BotID,
		SessionID:        r.options.RunID,
		Generation:       r.options.Generation,
		ActionRunID:      r.nextRun(),
		StepID:           scenarioCompleteStepID,
		Attempt:          1,
		Status:           status,
		ErrorCode:        errorCode,
		Message:          message,
		CorrelationToken: token,
		Result:           result,
		DurationMS:       duration,
		ObservedAt:       now,
	}, true
}

func (r *scenarioRunner) connectionEnded(reason string, now int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connEndedReason = reason
	if setter, ok := r.options.Capabilities.(scenarioConnectionReasonSetter); ok {
		setter.setConnectionEndReason(reason)
	}
	if r.current != nil && r.current.step.Type == "wait_spawn" {
		r.tickLocked(now)
		if r.terminal || r.current == nil {
			return
		}
	}
	r.cancelLocked("连接已结束: "+reason, now)
}

func (r *scenarioRunner) dispose() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disposed {
		return
	}
	if !r.terminal {
		r.cancelToken.cancelled = true
		r.cancelToken.reason = "Runner 已释放"
	}
	r.cleanupCurrentLocked()
	r.retryPending = false
	r.disposed = true
}

func (r *scenarioRunner) signal(signal actionSignal, now int64) signalReceipt {
	r.mu.Lock()
	defer r.mu.Unlock()
	if replay, ok := r.signalHistory[signal.SignalID]; ok {
		replay.Skipped = true
		return replay
	}
	if r.activeSignalIDs[signal.SignalID] {
		receipt := acceptedSignalReceipt(signal.SignalID)
		receipt.Skipped = true
		return receipt
	}
	if r.current != nil && r.deadlineReachedLocked(now) && !canAcceptBarrierDecision(r.current, signal, now, r.options.RunDeadline) {
		r.timeoutAttemptLocked(now)
		receipt := skippedSignalReceipt(signal.SignalID, "action_not_waiting", "动作已超过截止时间")
		r.rememberSignalLocked(receipt)
		return receipt
	}
	if r.current != nil && len(r.activeSignalIDs) >= maxActiveSignalIDs {
		receipt := skippedSignalReceipt(signal.SignalID, "signal_history_exhausted", "活动动作信号去重容量已满")
		r.rememberSignalLocked(receipt)
		return receipt
	}
	attempt := r.current
	receipt := r.routeSignalLocked(signal, now)
	if receipt.Accepted && attempt != nil && r.current == attempt {
		r.activeSignalIDs[signal.SignalID] = true
	}
	r.rememberSignalLocked(receipt)
	return receipt
}

func (r *scenarioRunner) routeSignalLocked(signal actionSignal, now int64) signalReceipt {
	if signal.SignalID == "" {
		return skippedSignalReceipt(signal.SignalID, "association_mismatch", "signalId 不能为空")
	}
	if _, late := r.terminalHistory[signal.ActionRunID]; late || r.current == nil {
		return r.routeLateSignalLocked(signal)
	}
	if mismatch := associationMismatch(r.current, r.options, signal); mismatch != "" {
		return skippedSignalReceipt(signal.SignalID, "association_mismatch", mismatch)
	}
	if signal.Type == "cancel" {
		r.cancelLocked("收到运行取消信号", now)
		return acceptedSignalReceipt(signal.SignalID)
	}
	signalAction, ok := r.current.action.(scenarioSignalAction)
	if !ok {
		return skippedSignalReceipt(signal.SignalID, "signal_type_mismatch", "当前动作不接受信号")
	}
	attempt := r.current
	result := r.callActionLocked(func() scenarioActionResult {
		return signalAction.signal(attempt.context, signal)
	})
	if r.current != attempt {
		return acceptedSignalReceipt(signal.SignalID)
	}
	if r.cancelToken.cancelled {
		return skippedSignalReceipt(signal.SignalID, "action_not_waiting", "动作正在取消")
	}
	if !result.SignalAccepted && result.State == "running" {
		message := result.Message
		if message == "" {
			message = "信号类型不匹配"
		}
		return skippedSignalReceipt(signal.SignalID, "signal_type_mismatch", message)
	}
	if result.SignalAccepted && result.State == "running" && attempt.step.Type == "barrier" {
		resolved := r.callActionLocked(func() scenarioActionResult {
			return attempt.action.tick(attempt.context, now)
		})
		resolved.SignalAccepted = true
		result = resolved
	}
	if result.State != "running" {
		if isBarrierTimeout(attempt, result) {
			r.timeoutAttemptLocked(now)
		} else {
			r.completeAttemptLocked(result.State, result, now)
		}
	}
	return acceptedSignalReceipt(signal.SignalID)
}

func (r *scenarioRunner) routeLateSignalLocked(signal actionSignal) signalReceipt {
	terminal, ok := r.terminalHistory[signal.ActionRunID]
	if !ok {
		return skippedSignalReceipt(signal.SignalID, "action_not_waiting", "动作已终态或不存在")
	}
	if mismatch := terminalAssociationMismatch(terminal, signal); mismatch != "" {
		return skippedSignalReceipt(signal.SignalID, "association_mismatch", mismatch)
	}
	if !signalTypeMatches(terminal.Step, signal) {
		return skippedSignalReceipt(signal.SignalID, "signal_type_mismatch", "信号类型不匹配")
	}
	receipt := acceptedSignalReceipt(signal.SignalID)
	receipt.Skipped = true
	return receipt
}

func (r *scenarioRunner) emitLocked(status string, result scenarioActionResult, now int64) {
	if r.current == nil || r.emit == nil {
		return
	}
	context := r.current.context
	token := result.CorrelationToken
	if token == "" {
		token = r.correlationToken
	}
	r.emit(actionEvent{
		BotID:            r.options.BotID,
		SessionID:        r.options.RunID,
		Generation:       r.options.Generation,
		ActionRunID:      context.ActionRunID,
		StepID:           context.Step.ID,
		Attempt:          int64(context.Attempt),
		Status:           status,
		ErrorCode:        result.ErrorCode,
		Message:          result.Message,
		CorrelationToken: token,
		Result:           boundedResult(result.Result),
		DurationMS:       max(0, now-context.StartedAt),
		ObservedAt:       now,
	})
}

func (r *scenarioRunner) cleanupCurrentLocked() {
	current := r.current
	if current == nil {
		return
	}
	r.current = nil
	clear(r.activeSignalIDs)
	r.ignoreActionErrorsLocked(current.action.dispose)
	r.options.Capabilities.clearPathfinderGoal()
}

func (r *scenarioRunner) callActionLocked(call func() scenarioActionResult) (result scenarioActionResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = scenarioActionResult{
				State: "failed", ErrorCode: "ACTION_INTERNAL_ERROR", Message: fmt.Sprint(recovered),
			}
		}
	}()
	result = call()
	if result.State == "" {
		result.State = "running"
	}
	return result
}

func (r *scenarioRunner) ignoreActionErrorsLocked(call func()) {
	defer func() { _ = recover() }()
	call()
}

func (r *scenarioRunner) ensureCorrelationTokenLocked() string {
	if r.correlationToken != "" {
		return r.correlationToken
	}
	return r.newCorrelationTokenLocked()
}

func (r *scenarioRunner) newCorrelationTokenLocked() string {
	r.correlationToken = newRunID()
	return r.correlationToken
}

func (r *scenarioRunner) rememberSignalLocked(receipt signalReceipt) {
	for len(r.signalHistory) >= maxSignalHistory && len(r.signalOrder) > 0 {
		oldest := r.signalOrder[0]
		r.signalOrder = r.signalOrder[1:]
		delete(r.signalHistory, oldest)
	}
	if _, exists := r.signalHistory[receipt.SignalID]; !exists {
		r.signalOrder = append(r.signalOrder, receipt.SignalID)
	}
	r.signalHistory[receipt.SignalID] = receipt
}

func (r *scenarioRunner) rememberTerminalLocked(current *runningAction) {
	for len(r.terminalHistory) >= maxTerminalHistory && len(r.terminalOrder) > 0 {
		oldest := r.terminalOrder[0]
		r.terminalOrder = r.terminalOrder[1:]
		delete(r.terminalHistory, oldest)
	}
	if _, exists := r.terminalHistory[current.context.ActionRunID]; !exists {
		r.terminalOrder = append(r.terminalOrder, current.context.ActionRunID)
	}
	r.terminalHistory[current.context.ActionRunID] = terminalAttempt{
		BotID:            r.options.BotID,
		RunID:            r.options.RunID,
		Generation:       r.options.Generation,
		ActionRunID:      current.context.ActionRunID,
		Step:             current.step,
		CorrelationToken: r.correlationToken,
	}
}

func canResolveAtDeadline(attempt *runningAction, now int64) bool {
	// 响应按到达时刻而非消费时刻判定，最后一拍只取已在截止前送达的结果。
	if attempt.step.Type == "wait_response" || attempt.step.Type == "barrier" {
		return true
	}
	if now != attempt.context.Deadline {
		return false
	}
	durationMS, ok := intrinsicDurationMS(attempt.step)
	return ok && durationMS > 0 && durationMS <= attempt.step.TimeoutMS &&
		attempt.context.StartedAt+durationMS <= now
}

func canSettleIntrinsicDuration(attempt *runningAction, now int64) bool {
	durationMS, ok := intrinsicDurationMS(attempt.step)
	return ok && durationMS > 0 && attempt.context.StartedAt+durationMS <= now
}

func canAcceptBarrierDecision(attempt *runningAction, signal actionSignal, now int64, runDeadline *int64) bool {
	return attempt.step.Type == "barrier" &&
		(signal.Type == "barrier-release" || signal.Type == "barrier-fail") &&
		now >= attempt.context.Deadline &&
		(runDeadline == nil || now < *runDeadline)
}

func isBarrierTimeout(attempt *runningAction, result scenarioActionResult) bool {
	return attempt.step.Type == "barrier" && result.ErrorCode == "BARRIER_TIMEOUT"
}

func intrinsicDurationMS(step scenarioStep) (int64, bool) {
	if step.Type == "attack_until" {
		if step.Stop.DurationMS == 0 {
			return 0, false
		}
		return step.Stop.DurationMS, true
	}
	if step.Type != "wait" && step.Type != "roam_in_area" && step.Type != "legacy_behavior" {
		return 0, false
	}
	if step.DurationMS == 0 {
		return 0, false
	}
	return step.DurationMS, true
}

func timeoutErrorCode(stepType string) string {
	switch stepType {
	case "wait_response":
		return "RESPONSE_TIMEOUT"
	case "file_control":
		return "STEP_TIMEOUT"
	case "wait_probe_event":
		return "PROBE_EVENT_TIMEOUT"
	case "barrier":
		return "BARRIER_TIMEOUT"
	case "move_to_and_wait":
		return "MOVE_TIMEOUT"
	case "attack_until":
		return "ATTACK_ASSERTION_UNMET"
	case "wait_spawn", "send_command":
		return "CONNECT_TIMEOUT"
	default:
		return "ACTION_INTERNAL_ERROR"
	}
}

func associationMismatch(current *runningAction, options scenarioRunnerOptions, signal actionSignal) string {
	if signal.BotID != options.BotID || signal.SessionID != options.RunID {
		return "运行或 Bot 关联不匹配"
	}
	if signal.Generation != options.Generation {
		return "generation 不匹配"
	}
	if signal.ActionRunID != current.context.ActionRunID || signal.StepID != current.step.ID {
		return "动作关联不匹配"
	}
	if signal.CorrelationToken != current.context.currentCorrelationToken() {
		return "correlationToken 不匹配"
	}
	return ""
}

func terminalAssociationMismatch(terminal terminalAttempt, signal actionSignal) string {
	if signal.BotID != terminal.BotID || signal.SessionID != terminal.RunID {
		return "运行或 Bot 关联不匹配"
	}
	if signal.Generation != terminal.Generation || signal.ActionRunID != terminal.ActionRunID {
		return "动作代际关联不匹配"
	}
	if signal.StepID != terminal.Step.ID || signal.CorrelationToken != terminal.CorrelationToken {
		return "动作 token 关联不匹配"
	}
	return ""
}

func signalTypeMatches(step scenarioStep, signal actionSignal) bool {
	if signal.Type == "cancel" {
		return true
	}
	if step.Type == "barrier" {
		return signal.Type == "barrier-release" || signal.Type == "barrier-fail"
	}
	eventType := signal.eventType()
	payload := signal.payloadMap()
	switch step.Type {
	case "wait_probe_event":
		return eventType == step.Event
	case "move_to_and_wait":
		areaID, _ := payload["areaId"].(string)
		return eventType == "area_arrived" && areaID == step.AreaID
	case "attack_until":
		return attackSignalMatches(step, eventType)
	}
	return false
}

func attackSignalMatches(step scenarioStep, eventType string) bool {
	switch eventType {
	case "damage", "damage_dealt", "kill", "entity_killed", "observation-start", "observation-complete":
		return true
	}
	return eventType != "" && eventType == step.Stop.ProbeEvent
}

func acceptedSignalReceipt(signalID string) signalReceipt {
	return signalReceipt{SignalID: signalID, Accepted: true, Skipped: false, Status: "accepted"}
}

func skippedSignalReceipt(signalID, code, message string) signalReceipt {
	return signalReceipt{
		SignalID: signalID, Accepted: false, Skipped: true, Status: "skipped",
		ErrorCode: code, Error: message,
	}
}

func boundedResult(result any) any {
	if result == nil {
		return nil
	}
	raw, err := marshalJSONNoEscape(result)
	if err != nil {
		return map[string]any{
			"preview": "", "truncated": true, "originalBytes": 0, "reason": "result 无法序列化",
		}
	}
	originalBytes := len(raw)
	if originalBytes <= maxScenarioResultBytes {
		return result
	}
	low, high, best := 0, originalBytes, ""
	for low <= high {
		middle := (low + high) / 2
		preview := truncateUTF8(raw, middle)
		candidate := struct {
			Preview       string `json:"preview"`
			Truncated     bool   `json:"truncated"`
			OriginalBytes int    `json:"originalBytes"`
		}{preview, true, originalBytes}
		encoded, encodeErr := marshalJSONNoEscape(candidate)
		if encodeErr == nil && len(encoded) <= maxScenarioResultBytes {
			best = preview
			low = middle + 1
		} else {
			high = middle - 1
		}
	}
	return struct {
		Preview       string `json:"preview"`
		Truncated     bool   `json:"truncated"`
		OriginalBytes int    `json:"originalBytes"`
	}{best, true, originalBytes}
}

func marshalJSONNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func truncateUTF8(raw []byte, maxBytes int) string {
	if maxBytes >= len(raw) {
		return string(raw)
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	slice := raw[:maxBytes]
	for len(slice) > 0 && !utf8.Valid(slice) {
		slice = slice[:len(slice)-1]
	}
	return string(slice)
}

func scenarioDistance(left point, right point) float64 {
	return math.Hypot(math.Hypot(left.X-right.X, left.Z-right.Z), left.Y-right.Y)
}

func scenarioGoalReached(position, goal point, radius float64) bool {
	return scenarioDistance(position, goal) <= radius+scenarioGoalEpsilon
}

func scenarioEntityIDString(id int32) string {
	return strconv.FormatInt(int64(id), 10)
}

func (s *actionSignal) payloadMap() map[string]any {
	s.decode()
	if s.payload == nil {
		return map[string]any{}
	}
	return s.payload
}

// rt.signal 将一条动作信号路由到对应 Bot 的场景状态机。
func (rt *jmRuntime) signal(signal actionSignal) signalReceipt {
	rt.mu.Lock()
	instance := rt.bots[signal.BotID]
	rt.mu.Unlock()
	if instance == nil {
		return skippedSignalReceipt(signal.SignalID, "ephemeral_unavailable", "Bot 不存在")
	}
	rt.mu.Lock()
	runner := instance.runner
	generation := instance.cfg.Generation
	stillCurrent := rt.bots[signal.BotID] == instance
	rt.mu.Unlock()
	if !stillCurrent {
		return skippedSignalReceipt(signal.SignalID, "ephemeral_unavailable", "Bot 不存在")
	}
	if runner != nil {
		return runner.signal(signal, time.Now().UnixMilli())
	}
	if signal.Generation != 0 && generation != 0 && signal.Generation != generation {
		receipt := skippedSignalReceipt(signal.SignalID, "generation_conflict", "Bot generation 不匹配")
		receipt.Status = "conflict"
		return receipt
	}
	return acceptedSignalReceipt(signal.SignalID)
}

func (rt *jmRuntime) signalBatch(signals []actionSignal) []signalReceipt {
	if len(signals) > maxSignalActionsPerCall {
		receipts := make([]signalReceipt, len(signals))
		for n, signal := range signals {
			receipts[n] = skippedSignalReceipt(signal.SignalID, "batch_limit_exceeded", "单批最多 100 条动作信号")
		}
		return receipts
	}
	receipts := make([]signalReceipt, len(signals))
	for n, signal := range signals {
		receipts[n] = rt.signal(signal)
	}
	return receipts
}

var _ = strings.TrimSpace
