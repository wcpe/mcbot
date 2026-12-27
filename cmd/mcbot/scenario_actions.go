package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/data"
)

const (
	localArrivalStableMS = 500
	// attackReach 对齐原版实体交互距离 3.0（留 0.1 余量）：超过它服务端
	// 直接丢弃 use_entity，客户端计数照涨但零伤害（真服实测 4.0 全落空）。
	attackReach             = 2.9
	defaultTargetNotFoundMS = 5000
	defaultRoamGoalRadius   = 1.0
	// scenarioGoalEpsilon 吸收 WalkToward 在目标半径边界停步与浮点误差，
	// 避免 Bot 已停在半径上却被判定为未到达并累积 PATH_NOT_FOUND。
	scenarioGoalEpsilon = 0.05
)

func createScenarioAction(step scenarioStep) scenarioAction {
	switch step.Type {
	case "wait_spawn":
		return &waitSpawnAction{}
	case "wait":
		return &waitAction{}
	case "send_command":
		return &sendCommandAction{}
	case "wait_probe_event":
		return &waitProbeEventAction{}
	case "barrier":
		return &barrierAction{}
	case "roam_in_area":
		return &roamInAreaAction{}
	case "move_to_and_wait":
		return &moveToAndWaitAction{}
	case "find_entity":
		return &findEntityAction{}
	case "attack_until":
		return &attackUntilAction{}
	case "respawn_and_rejoin":
		return &respawnAndRejoinAction{}
	case "bot_op":
		return &botOpAction{}
	default:
		return &unsupportedAction{stepType: step.Type}
	}
}

func actionSucceeded(result any) scenarioActionResult {
	return scenarioActionResult{State: "succeeded", Result: result}
}

func actionRunning(result any, message string) scenarioActionResult {
	return scenarioActionResult{State: "running", Result: result, Message: message}
}

func actionFailed(code, message string, result any) scenarioActionResult {
	return scenarioActionResult{State: "failed", ErrorCode: code, Message: message, Result: result}
}

func invalidScenarioStep(message string) scenarioActionResult {
	return actionFailed("ACTION_INTERNAL_ERROR", message, nil)
}

type waitSpawnAction struct{}

func (a *waitSpawnAction) result(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Capabilities.isSpawned() {
		return actionSucceeded(map[string]any{"spawned": true})
	}
	if reason := ctx.Capabilities.connectionEndReason(); reason != "" {
		return actionFailed("CONNECT_ENDED", "连接已结束: "+reason, nil)
	}
	return actionRunning(map[string]any{"type": "waiting", "wait": "spawn"}, "")
}

func (a *waitSpawnAction) start(ctx *scenarioActionContext) scenarioActionResult {
	return a.result(ctx)
}

func (a *waitSpawnAction) tick(ctx *scenarioActionContext, _ int64) scenarioActionResult {
	return a.result(ctx)
}

func (a *waitSpawnAction) cancel(*scenarioActionContext, string) {}
func (a *waitSpawnAction) dispose()                              {}

type waitAction struct {
	minHealth     float32
	hasMinHealth  bool
	lastHealth    float32
	hasLastHealth bool
	damageEvents  int
}

// sampleVitals 采样自身生命观测量：终值、窗口最小值与掉血次数。
// 玩家目标的生命值不经实体 metadata 下发，受害者自身 update_health
// 是判定"伤害是否真正生效"的权威证据。
func (a *waitAction) sampleVitals(ctx *scenarioActionContext) map[string]any {
	vitals := map[string]any{}
	reporter, ok := ctx.Capabilities.(scenarioHealthReporter)
	if !ok {
		return vitals
	}
	health, known := reporter.health()
	if !known {
		return vitals
	}
	if !a.hasMinHealth || health < a.minHealth {
		a.minHealth, a.hasMinHealth = health, true
	}
	if a.hasLastHealth && health < a.lastHealth-0.001 {
		a.damageEvents++
	}
	a.lastHealth, a.hasLastHealth = health, true
	vitals["health"] = health
	vitals["minHealth"] = a.minHealth
	vitals["damageEvents"] = a.damageEvents
	return vitals
}

func (a *waitAction) result(ctx *scenarioActionContext, now int64) scenarioActionResult {
	durationMS := ctx.Step.DurationMS
	if durationMS <= 0 {
		return invalidScenarioStep("wait 缺少 durationMs")
	}
	vitals := a.sampleVitals(ctx)
	if now-ctx.StartedAt >= durationMS {
		result := map[string]any{"durationMs": durationMS}
		for key, value := range vitals {
			result[key] = value
		}
		return actionSucceeded(result)
	}
	running := map[string]any{"type": "waiting", "wait": "duration", "durationMs": durationMS}
	for key, value := range vitals {
		running[key] = value
	}
	return actionRunning(running, "")
}

func (a *waitAction) start(ctx *scenarioActionContext) scenarioActionResult {
	return a.result(ctx, ctx.StartedAt)
}

func (a *waitAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	return a.result(ctx, now)
}

func (a *waitAction) cancel(*scenarioActionContext, string) {}
func (a *waitAction) dispose()                              {}

type sendCommandAction struct {
	command    string
	hasCommand bool
}

// botOpAction 执行命名原版操作；具体协议细节由 bot.VanillaOp 分发。
type botOpAction struct {
	result scenarioActionResult
	done   bool
}

type scenarioVanillaOperator interface {
	vanillaOp(name string, args json.RawMessage) (any, error)
}

func (a *botOpAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if strings.TrimSpace(ctx.Step.Op) == "" {
		return invalidScenarioStep("bot_op 缺少 op")
	}
	return a.tick(ctx, ctx.StartedAt)
}

func (a *botOpAction) tick(ctx *scenarioActionContext, _ int64) scenarioActionResult {
	if a.done {
		return a.result
	}
	if !ctx.Capabilities.isSpawned() {
		return actionRunning(map[string]any{"type": "waiting", "wait": "spawn"}, "")
	}
	operator, ok := ctx.Capabilities.(scenarioVanillaOperator)
	if !ok {
		a.done, a.result = true, actionFailed("ACTION_INTERNAL_ERROR", "当前运行时未提供原版操作面", nil)
		return a.result
	}
	out, err := operator.vanillaOp(ctx.Step.Op, ctx.Step.Args)
	a.done = true
	if err != nil {
		a.result = actionFailed(structuredErrorCode(err), err.Error(), map[string]any{"op": ctx.Step.Op})
		return a.result
	}
	a.result = actionSucceeded(map[string]any{"op": ctx.Step.Op, "result": out})
	return a.result
}

func (a *botOpAction) cancel(*scenarioActionContext, string) {}
func (a *botOpAction) dispose()                              {}

func (a *sendCommandAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.Command == "" {
		return invalidScenarioStep("send_command 缺少 command")
	}
	ctx.newCorrelationToken()
	expanded, err := expandScenarioTemplate(ctx.Step.Command, ctx.templateVariables())
	if err != nil {
		return invalidScenarioStep(err.Error())
	}
	if !ctx.Capabilities.isSpawned() {
		a.command, a.hasCommand = expanded, true
		result := actionRunning(map[string]any{"type": "waiting", "wait": "spawn"}, "")
		result.CorrelationToken = ctx.currentCorrelationToken()
		return result
	}
	return a.sendNow(ctx, expanded)
}

func (a *sendCommandAction) tick(ctx *scenarioActionContext, _ int64) scenarioActionResult {
	if !a.hasCommand {
		return actionSucceeded(map[string]any{"sent": true})
	}
	if !ctx.Capabilities.isSpawned() {
		return actionRunning(map[string]any{"type": "waiting", "wait": "spawn"}, "")
	}
	command := a.command
	a.hasCommand = false
	return a.sendNow(ctx, command)
}

func (a *sendCommandAction) sendNow(ctx *scenarioActionContext, command string) scenarioActionResult {
	if err := ctx.Capabilities.chat(command); err != nil {
		return actionFailed(structuredErrorCode(err), err.Error(), nil)
	}
	result := actionSucceeded(map[string]any{"sent": true})
	result.CorrelationToken = ctx.currentCorrelationToken()
	return result
}

func (a *sendCommandAction) cancel(*scenarioActionContext, string) {}
func (a *sendCommandAction) dispose()                              {}

type waitProbeEventAction struct{}

func (a *waitProbeEventAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.Event == "" {
		return invalidScenarioStep("wait_probe_event 缺少 event")
	}
	result := actionRunning(map[string]any{
		"type": "waiting", "wait": "external", "eventType": ctx.Step.Event,
	}, "")
	result.CorrelationToken = ctx.ensureCorrelationToken()
	return result
}

func (a *waitProbeEventAction) tick(*scenarioActionContext, int64) scenarioActionResult {
	return actionRunning(nil, "")
}

func (a *waitProbeEventAction) signal(ctx *scenarioActionContext, signal actionSignal) scenarioActionResult {
	eventType := signal.eventType()
	if eventType != ctx.Step.Event {
		return actionRunning(nil, "探针事件类型不匹配")
	}
	payload := signal.payloadMap()
	if payload == nil {
		payload = map[string]any{}
	}
	result := actionSucceeded(map[string]any{"eventType": eventType, "payload": payload})
	result.SignalAccepted = true
	return result
}

func (a *waitProbeEventAction) cancel(*scenarioActionContext, string) {}
func (a *waitProbeEventAction) dispose()                              {}

type barrierAction struct {
	releaseAt  int64
	hasRelease bool
	failAt     int64
	hasFail    bool
}

func (a *barrierAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.Key == "" || !validBarrierRelease(ctx.Step.Release) {
		return invalidScenarioStep("barrier 缺少 key 或 release")
	}
	timeoutPolicy := ctx.Step.TimeoutPolicy
	if timeoutPolicy == "" {
		timeoutPolicy = "fail"
	}
	result := actionRunning(map[string]any{
		"type":           "barrier-arrived",
		"stageIndex":     ctx.StageIndex,
		"cohortKey":      ctx.CohortKey,
		"barrierKey":     ctx.Step.Key,
		"round":          ctx.Attempt,
		"release":        decodeRawJSON(ctx.Step.Release),
		"timeoutPolicy":  timeoutPolicy,
		"deadlineUnixMs": ctx.Deadline,
	}, "")
	result.CorrelationToken = ctx.ensureCorrelationToken()
	return result
}

func (a *barrierAction) tick(_ *scenarioActionContext, now int64) scenarioActionResult {
	if a.hasRelease && now >= a.releaseAt {
		return actionSucceeded(map[string]any{"releaseAtUnixMs": a.releaseAt})
	}
	if a.hasFail && now >= a.failAt {
		return actionFailed("BARRIER_TIMEOUT", "屏障在统一截止时间未达到释放条件", nil)
	}
	return actionRunning(nil, "")
}

func (a *barrierAction) signal(ctx *scenarioActionContext, signal actionSignal) scenarioActionResult {
	payload := signal.payloadMap()
	round, ok := payloadInt64(payload, "round")
	if !ok || round != int64(ctx.Attempt) {
		return actionRunning(nil, "屏障信号 round 不匹配")
	}
	switch signal.Type {
	case "barrier-release":
		releaseAt, ok := payloadInt64(payload, "releaseAtUnixMs")
		if !ok || releaseAt > ctx.Deadline {
			return actionRunning(nil, "屏障释放时间无效")
		}
		a.releaseAt, a.hasRelease = releaseAt, true
		a.failAt, a.hasFail = 0, false
		result := actionRunning(map[string]any{"releaseAtUnixMs": releaseAt}, "")
		result.SignalAccepted = true
		return result
	case "barrier-fail":
		failAt, ok := payloadInt64(payload, "failAtUnixMs")
		if !ok || failAt > ctx.Deadline {
			return actionRunning(nil, "屏障失败时间无效")
		}
		if !a.hasRelease {
			a.failAt, a.hasFail = failAt, true
		}
		result := actionRunning(map[string]any{"failAtUnixMs": failAt}, "")
		result.SignalAccepted = true
		return result
	default:
		return actionRunning(nil, "屏障信号类型不匹配")
	}
}

func (a *barrierAction) cancel(*scenarioActionContext, string) {}
func (a *barrierAction) dispose()                              {}

func validBarrierRelease(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var release struct {
		Type  string `json:"type"`
		Value *int   `json:"value"`
	}
	if err := json.Unmarshal(raw, &release); err != nil {
		return false
	}
	if release.Type != "all" && release.Type != "count" && release.Type != "percent" {
		return false
	}
	if release.Type == "all" {
		return true
	}
	return release.Value != nil && *release.Value > 0 && (release.Type != "percent" || *release.Value <= 100)
}

func decodeRawJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}

type roamInAreaAction struct {
	random      *scenarioRandom
	goal        *point
	hasGoal     bool
	pauseUntil  int64
	hasPause    bool
	waypoint    int
	failures    int
	events      scenarioPathfinderEvents
	needsReplan bool
}

func (a *roamInAreaAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if errText := validateRoam(ctx); errText != "" {
		return invalidScenarioStep(errText)
	}
	a.random = newScenarioRandom(fmt.Sprintf("%d|%d|%s", ctx.Seed, ctx.BotOrdinal, ctx.Step.ID))
	a.events = ctx.Capabilities.pathfinderEvents()
	a.waypoint = a.initialWaypoint(ctx)
	goal := a.nextGoal(ctx)
	a.goal, a.hasGoal = &goal, true
	return a.installGoal(ctx)
}

func (a *roamInAreaAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if now-ctx.StartedAt >= ctx.Step.DurationMS {
		return actionSucceeded(a.result())
	}
	if failure := a.handlePathFailures(ctx); failure != nil {
		return *failure
	}
	if a.needsReplan {
		return a.replan(ctx)
	}
	if a.hasPause {
		return a.tickPause(ctx, now)
	}
	position, ok := ctx.Capabilities.getPosition()
	if a.hasGoal && ok && scenarioGoalReached(position, *a.goal, defaultRoamGoalRadius) {
		a.beginPause(ctx, now)
	}
	return actionRunning(a.result(), "")
}

func (a *roamInAreaAction) handlePathFailures(ctx *scenarioActionContext) *scenarioActionResult {
	current := ctx.Capabilities.pathfinderEvents()
	delta := max(int64(0), current.PathFailed-a.events.PathFailed)
	a.events = current
	if delta == 0 {
		return nil
	}
	a.failures += int(delta)
	if a.failures >= maxPathFailures(ctx.Step) {
		result := actionFailed("PATH_NOT_FOUND", "连续路径失败次数达到上限", a.result())
		return &result
	}
	a.needsReplan = true
	return nil
}

func (a *roamInAreaAction) replan(ctx *scenarioActionContext) scenarioActionResult {
	goal := a.nextGoal(ctx)
	a.goal, a.hasGoal = &goal, true
	a.needsReplan = false
	return a.installGoal(ctx)
}

func (a *roamInAreaAction) installGoal(ctx *scenarioActionContext) scenarioActionResult {
	goal := *a.goal
	result := ctx.Capabilities.setPathfinderGoal(scenarioPathfinderGoal{Position: goal, Radius: defaultRoamGoalRadius})
	if ctx.CancelToken.cancelled {
		ctx.Capabilities.clearPathfinderGoal()
		return actionRunning(a.result(), "")
	}
	a.needsReplan = result.Status == "failed"
	if result.Status == "unavailable" {
		return actionFailed("PATHFINDER_UNAVAILABLE", "pathfinder 不可用", a.result())
	}
	if result.Status == "failed" {
		a.failures++
		if a.failures >= maxPathFailures(ctx.Step) {
			message := result.Message
			if message == "" {
				message = "无法规划路径"
			}
			return actionFailed("PATH_NOT_FOUND", message, a.result())
		}
	}
	return actionRunning(a.result(), "")
}

func (a *roamInAreaAction) tickPause(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if now < a.pauseUntil {
		return actionRunning(a.result(), "")
	}
	a.hasPause = false
	a.failures = 0
	goal := a.nextGoal(ctx)
	a.goal, a.hasGoal = &goal, true
	a.needsReplan = false
	return a.installGoal(ctx)
}

func (a *roamInAreaAction) beginPause(ctx *scenarioActionContext, now int64) {
	ctx.Capabilities.clearPathfinderGoal()
	minimum := ctx.Step.PauseMS.Min
	maximum := ctx.Step.PauseMS.Max
	if maximum < minimum {
		maximum = minimum
	}
	a.pauseUntil = now + int64(a.random.intRange(minimum, maximum))
	a.hasPause = true
}

func (a *roamInAreaAction) nextGoal(ctx *scenarioActionContext) point {
	area := ctx.Step.Area
	if area.Type == "waypoints" {
		if len(area.Waypoints) == 0 {
			return point{}
		}
		target := area.Waypoints[a.waypoint%len(area.Waypoints)]
		a.waypoint = (a.waypoint + 1) % len(area.Waypoints)
		return target
	}
	angle := a.random.next() * math.Pi * 2
	distance := math.Sqrt(a.random.next()) * area.Radius
	return point{
		X: area.Center.X + math.Cos(angle)*distance,
		Y: area.Center.Y,
		Z: area.Center.Z + math.Sin(angle)*distance,
	}
}

func (a *roamInAreaAction) initialWaypoint(ctx *scenarioActionContext) int {
	area := ctx.Step.Area
	if area.Type == "waypoints" && len(area.Waypoints) > 0 {
		return a.random.intRange(0, len(area.Waypoints)-1)
	}
	return 0
}

func (a *roamInAreaAction) result() map[string]any {
	result := map[string]any{"pathFailures": a.failures}
	if a.hasGoal && a.goal != nil {
		result["target"] = *a.goal
	}
	if a.hasPause {
		result["pauseUntil"] = a.pauseUntil
	}
	return result
}

func (a *roamInAreaAction) cancel(*scenarioActionContext, string) {}
func (a *roamInAreaAction) dispose()                              {}

func validateRoam(ctx *scenarioActionContext) string {
	if ctx.Seed == 0 && ctx.BotOrdinal == 0 {
		return "roam_in_area 缺少稳定 seed 或 botOrdinal"
	}
	if ctx.Step.DurationMS <= 0 {
		return "roam_in_area 缺少 durationMs"
	}
	area := ctx.Step.Area
	if area.Type != "radius" && area.Type != "waypoints" {
		return "roam_in_area area 无效"
	}
	if area.Type == "radius" && (!area.Center.valid() || area.Radius <= 0) {
		return "roam radius 缺少 center 或 radius"
	}
	if area.Type == "waypoints" {
		if len(area.Waypoints) == 0 {
			return "roam waypoints 无效"
		}
		for _, waypoint := range area.Waypoints {
			if !waypoint.valid() {
				return "roam waypoints 无效"
			}
		}
	}
	return ""
}

type moveToAndWaitAction struct {
	target       point
	hasTarget    bool
	radius       float64
	arrivedAt    int64
	hasArrivedAt bool
	localArrived bool
	probeArrived bool
	events       scenarioPathfinderEvents
}

func (a *moveToAndWaitAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.Pos == nil || ctx.Step.Radius <= 0 {
		return invalidScenarioStep("move_to_and_wait 缺少 pos 或 radius")
	}
	a.target, a.hasTarget = *ctx.Step.Pos, true
	a.radius = ctx.Step.Radius
	a.events = ctx.Capabilities.pathfinderEvents()
	result := ctx.Capabilities.setPathfinderGoal(scenarioPathfinderGoal{Position: a.target, Radius: a.radius})
	if ctx.CancelToken.cancelled {
		ctx.Capabilities.clearPathfinderGoal()
		return actionRunning(a.result(), "")
	}
	if result.Status == "unavailable" {
		return actionFailed("PATHFINDER_UNAVAILABLE", "pathfinder 不可用", nil)
	}
	if result.Status == "failed" {
		message := result.Message
		if message == "" {
			message = "无法规划路径"
		}
		return actionFailed("PATH_NOT_FOUND", message, nil)
	}
	running := actionRunning(a.result(), "")
	running.CorrelationToken = ctx.ensureCorrelationToken()
	return running
}

func (a *moveToAndWaitAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	current := ctx.Capabilities.pathfinderEvents()
	if current.PathFailed > a.events.PathFailed {
		return actionFailed("PATH_NOT_FOUND", "目标路径不可达", a.result())
	}
	a.events = current
	a.updateLocalArrival(ctx, now)
	if a.completed(ctx) {
		return actionSucceeded(a.result())
	}
	return actionRunning(a.result(), "")
}

func (a *moveToAndWaitAction) signal(ctx *scenarioActionContext, signal actionSignal) scenarioActionResult {
	payload := signal.payloadMap()
	areaID, _ := payload["areaId"].(string)
	if signal.eventType() != "area_arrived" || areaID != ctx.Step.AreaID {
		return actionRunning(nil, "抵达探针事件或 areaId 不匹配")
	}
	a.probeArrived = true
	result := actionRunning(a.result(), "")
	if a.completed(ctx) {
		result = actionSucceeded(a.result())
	}
	result.SignalAccepted = true
	return result
}

func (a *moveToAndWaitAction) updateLocalArrival(ctx *scenarioActionContext, now int64) {
	position, ok := ctx.Capabilities.getPosition()
	if !ok || !scenarioGoalReached(position, a.target, a.radius) {
		a.hasArrivedAt = false
		a.localArrived = false
		return
	}
	if !a.hasArrivedAt {
		a.arrivedAt, a.hasArrivedAt = now, true
	}
	a.localArrived = now-a.arrivedAt >= localArrivalStableMS
}

func (a *moveToAndWaitAction) completed(ctx *scenarioActionContext) bool {
	return a.localArrived && (ctx.Step.RequireProbeEvent != "area_arrived" || a.probeArrived)
}

func (a *moveToAndWaitAction) result() map[string]any {
	result := map[string]any{
		"localArrived": a.localArrived,
		"probeArrived": a.probeArrived,
	}
	if a.hasTarget {
		result["target"] = a.target
	}
	return result
}

func (a *moveToAndWaitAction) cancel(*scenarioActionContext, string) {}
func (a *moveToAndWaitAction) dispose()                              {}

type findEntityAction struct{}

func (a *findEntityAction) start(ctx *scenarioActionContext) scenarioActionResult {
	selected, has, errorText := selectScenarioEntity(ctx, ctx.Step.Selector)
	if errorText != "" {
		return invalidScenarioStep(errorText)
	}
	if !has {
		return actionFailed("TARGET_NOT_FOUND", "未找到符合条件的实体", nil)
	}
	ctx.setLockedEntityID(selected.ID, true)
	return actionSucceeded(map[string]any{"entityId": selected.ID})
}

func (a *findEntityAction) tick(ctx *scenarioActionContext, _ int64) scenarioActionResult {
	return a.start(ctx)
}

func (a *findEntityAction) cancel(*scenarioActionContext, string) {}
func (a *findEntityAction) dispose()                              {}

type attackUntilAction struct {
	damage               float64
	kills                int
	damageEvents         int
	clientAttackAttempts int
	nextAttackAt         int64
	missingSince         int64
	hasMissingSince      bool
	hadTarget            bool
	targetEntityID       int32
	hasTargetEntityID    bool
	targetDead           bool
	attemptsByTarget     map[int32]int
	chaseGoal            *point
	searchGoal           *point
	searchRandom         *scenarioRandom
	searchWaypoint       int
	pathEvents           scenarioPathfinderEvents
	pathFailures         int
	pathfinderGoals      int
	reacquireCount       int
	respawnCount         int
	respawnRequestedAt   int64
	hasRespawnRequested  bool
	respawnSpawnSeq      int64
	observationStart     int64
	hasObservationStart  bool
	evidenceWindowMS     int64
	evidenceSatisfied    *bool
	windowCounts         map[int64]int
	probeEvents          map[string]bool
	serverEvidenceSeen   bool
	lastTargetHealth     float32
	hasTargetHealth      bool
	lastTargetHurtCount  int
	hasTargetHurtCount   bool
}

func (a *attackUntilAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if errorText := validateAttack(ctx.Step); errorText != "" {
		return invalidScenarioStep(errorText)
	}
	a.nextAttackAt = ctx.StartedAt
	a.pathEvents = ctx.Capabilities.pathfinderEvents()
	a.searchRandom = newScenarioRandom(fmt.Sprintf("%d|%d|%s|search", ctx.Seed, ctx.BotOrdinal, ctx.Step.ID))
	if area := ctx.Step.SearchArea; area != nil && area.Type == "waypoints" && len(area.Waypoints) > 0 {
		a.searchWaypoint = a.searchRandom.intRange(0, len(area.Waypoints)-1)
	}
	a.evidenceWindowMS = ctx.Step.Stop.EvidenceWindowMS
	a.windowCounts = map[int64]int{}
	a.probeEvents = map[string]bool{}
	return a.drive(ctx, ctx.StartedAt)
}

func (a *attackUntilAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	a.observeClientEvidence(ctx, now)
	a.updateLocalEvidenceSatisfied(ctx, now)
	durationMS := ctx.Step.Stop.DurationMS
	if now-ctx.StartedAt >= durationMS {
		return a.finishAtDeadline(ctx)
	}
	if a.earlyCompletionSatisfied(ctx.Step) {
		return actionSucceeded(a.result())
	}
	result := a.drive(ctx, now)
	if result.State == "running" && a.earlyCompletionSatisfied(ctx.Step) {
		return actionSucceeded(a.result())
	}
	return result
}

func (a *attackUntilAction) signal(ctx *scenarioActionContext, signal actionSignal) scenarioActionResult {
	eventType := signal.eventType()
	payload := signal.payloadMap()
	if eventType == "observation-start" {
		return a.startObservation(signal, payload)
	}
	if eventType == "observation-complete" {
		return a.completeObservation(ctx, signal, payload)
	}
	if !a.applyTrustedEvent(ctx, signal, eventType, payload) {
		return actionRunning(nil, "攻击信号类型不匹配")
	}
	satisfied := a.earlyCompletionSatisfied(ctx.Step)
	result := actionRunning(a.result(), "")
	if satisfied {
		result = actionSucceeded(a.result())
	}
	result.SignalAccepted = true
	return result
}

func (a *attackUntilAction) drive(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if ctx.CancelToken.cancelled {
		return actionRunning(a.result(), "")
	}
	if respawn := a.handleRespawn(ctx, now); respawn != nil {
		return *respawn
	}
	target, failure := a.resolveTarget(ctx, now)
	if failure != nil {
		return *failure
	}
	if target == nil {
		return actionRunning(a.result(), "")
	}
	a.observeClientEvidence(ctx, now)
	a.targetDead = target.Dead
	if chase := a.chase(ctx, *target); chase != nil || ctx.CancelToken.cancelled {
		if chase != nil {
			return *chase
		}
		return actionRunning(a.result(), "")
	}
	position, _ := ctx.Capabilities.getPosition()
	if scenarioDistance(position, target.Position) <= attackReach && now >= a.nextAttackAt {
		if !ctx.Capabilities.attack(target.ID) {
			a.resetTarget(ctx)
			if !a.hasMissingSince {
				a.missingSince, a.hasMissingSince = now, true
			}
			return actionRunning(a.result(), "")
		}
		a.clientAttackAttempts++
		if a.attemptsByTarget == nil {
			a.attemptsByTarget = map[int32]int{}
		}
		a.attemptsByTarget[target.ID]++
		a.nextAttackAt = now + ctx.Step.AttackIntervalMS
	}
	return actionRunning(a.result(), "")
}

func (a *attackUntilAction) resolveTarget(ctx *scenarioActionContext, now int64) (*scenarioEntity, *scenarioActionResult) {
	entities := ctx.Capabilities.entities()
	lockedID, hasLocked := ctx.lockedEntityID()
	if hasLocked {
		for i := range entities {
			if entities[i].ID == lockedID && scenarioEntityAlive(entities[i]) {
				locked := entities[i]
				a.hadTarget = true
				a.targetEntityID, a.hasTargetEntityID = locked.ID, true
				a.hasMissingSince = false
				return &locked, nil
			}
		}
	}
	ctx.setLockedEntityID(0, false)
	a.targetEntityID, a.hasTargetEntityID = 0, false
	maySelect := !a.hadTarget || ctx.Step.Reacquire == nil || *ctx.Step.Reacquire
	if maySelect {
		selected, has, errorText := selectScenarioEntity(ctx, ctx.Step.Selector)
		if errorText != "" {
			result := invalidScenarioStep(errorText)
			return nil, &result
		}
		if has {
			if a.hadTarget {
				a.reacquireCount++
			}
			a.hadTarget = true
			a.targetEntityID, a.hasTargetEntityID = selected.ID, true
			a.searchGoal = nil
			ctx.setLockedEntityID(selected.ID, true)
			a.hasMissingSince = false
			return &selected, nil
		}
	}
	if search := a.search(ctx); search != nil {
		return nil, search
	}
	if !a.hasMissingSince {
		a.missingSince, a.hasMissingSince = now, true
	}
	timeout := int64(defaultTargetNotFoundMS)
	if ctx.Step.TargetNotFoundTimeoutMS != nil {
		timeout = *ctx.Step.TargetNotFoundTimeoutMS
	}
	if now-a.missingSince >= timeout {
		result := actionFailed("TARGET_NOT_FOUND", "目标空窗超过允许时长", a.result())
		return nil, &result
	}
	return nil, nil
}

func (a *attackUntilAction) handleRespawn(ctx *scenarioActionContext, now int64) *scenarioActionResult {
	config := ctx.Step.Respawn
	if config == nil {
		return nil
	}
	if a.hasRespawnRequested {
		if ctx.Capabilities.spawnEventSeq() > a.respawnSpawnSeq && ctx.Capabilities.isSpawned() && !ctx.Capabilities.isDead() {
			a.hasRespawnRequested = false
			a.resetTarget(ctx)
			return nil
		}
		timeout := config.TimeoutMS
		if timeout <= 0 {
			timeout = 10000
		}
		if now-a.respawnRequestedAt >= timeout {
			result := actionFailed("RESPAWN_TIMEOUT", "重生等待超时", a.result())
			return &result
		}
		value := actionRunning(a.result(), "")
		return &value
	}
	if !ctx.Capabilities.isDead() {
		return nil
	}
	maxAttempts := config.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	if a.respawnCount >= maxAttempts {
		result := actionFailed("RESPAWN_LIMIT_EXCEEDED", "重生次数达到上限", a.result())
		return &result
	}
	a.respawnSpawnSeq = ctx.Capabilities.spawnEventSeq()
	a.respawnRequestedAt, a.hasRespawnRequested = now, true
	a.respawnCount++
	a.resetTarget(ctx)
	ctx.Capabilities.respawn()
	value := actionRunning(a.result(), "")
	return &value
}

func (a *attackUntilAction) search(ctx *scenarioActionContext) *scenarioActionResult {
	area := ctx.Step.SearchArea
	if area == nil {
		return nil
	}
	events := ctx.Capabilities.pathfinderEvents()
	failedPath := events.PathFailed > a.pathEvents.PathFailed
	reachedGoal := events.GoalReached > a.pathEvents.GoalReached
	a.pathEvents = events
	if failedPath || reachedGoal {
		a.searchGoal = nil
	}
	if a.searchGoal != nil {
		value := actionRunning(a.result(), "")
		return &value
	}
	origin, hasOrigin := ctx.Capabilities.getPosition()
	goal := a.nextSearchGoal(area, origin, hasOrigin)
	if goal == nil {
		return nil
	}
	result := ctx.Capabilities.setPathfinderGoal(scenarioPathfinderGoal{Position: *goal, Radius: 1})
	if ctx.CancelToken.cancelled {
		ctx.Capabilities.clearPathfinderGoal()
		value := actionRunning(a.result(), "")
		return &value
	}
	if result.Status == "unavailable" {
		value := actionFailed("PATHFINDER_UNAVAILABLE", "pathfinder 不可用", a.result())
		return &value
	}
	if result.Status == "failed" {
		a.pathFailures++
		a.searchGoal = nil
		if a.pathFailures >= maxPathFailures(ctx.Step) {
			message := result.Message
			if message == "" {
				message = "无法规划搜敌路径"
			}
			value := actionFailed("PATH_NOT_FOUND", message, a.result())
			return &value
		}
		value := actionRunning(a.result(), "")
		return &value
	}
	a.pathfinderGoals++
	a.searchGoal = goal
	value := actionRunning(a.result(), "")
	return &value
}

func (a *attackUntilAction) chase(ctx *scenarioActionContext, entity scenarioEntity) *scenarioActionResult {
	position, _ := ctx.Capabilities.getPosition()
	if !ctx.Step.Chase || scenarioDistance(position, entity.Position) <= attackReach {
		if a.chaseGoal != nil {
			ctx.Capabilities.clearPathfinderGoal()
		}
		a.chaseGoal = nil
		return nil
	}
	events := ctx.Capabilities.pathfinderEvents()
	failedPath := events.PathFailed > a.pathEvents.PathFailed
	a.pathEvents = events
	if !failedPath && a.chaseGoal != nil && scenarioDistance(*a.chaseGoal, entity.Position) < 0.5 {
		return nil
	}
	result := ctx.Capabilities.setPathfinderGoal(scenarioPathfinderGoal{
		Position: entity.Position, Radius: attackReach - 0.5,
	})
	if ctx.CancelToken.cancelled {
		ctx.Capabilities.clearPathfinderGoal()
		value := actionRunning(a.result(), "")
		return &value
	}
	if result.Status == "unavailable" {
		value := actionFailed("PATHFINDER_UNAVAILABLE", "pathfinder 不可用", a.result())
		return &value
	}
	if result.Status == "failed" || failedPath {
		return a.chaseFailed(ctx, result.Message)
	}
	a.pathFailures = 0
	a.pathfinderGoals++
	goal := entity.Position
	a.chaseGoal = &goal
	return nil
}

func (a *attackUntilAction) chaseFailed(ctx *scenarioActionContext, message string) *scenarioActionResult {
	a.pathFailures++
	a.resetTarget(ctx)
	if ctx.Step.SearchArea != nil && a.pathFailures < maxPathFailures(ctx.Step) {
		value := actionRunning(a.result(), "")
		return &value
	}
	if message == "" {
		message = "无法追击目标"
	}
	value := actionFailed("PATH_NOT_FOUND", message, a.result())
	return &value
}

func (a *attackUntilAction) resetTarget(ctx *scenarioActionContext) {
	ctx.setLockedEntityID(0, false)
	a.targetEntityID, a.hasTargetEntityID = 0, false
	a.chaseGoal = nil
	a.searchGoal = nil
	ctx.Capabilities.clearPathfinderGoal()
}

func (a *attackUntilAction) nextSearchGoal(area *scenarioArea, origin point, hasOrigin bool) *point {
	if area == nil {
		return nil
	}
	if area.Type == "radius" {
		center, radius := area.Center, area.Radius
		var fallback *point
		for attempt := 0; attempt < 4; attempt++ {
			angle := a.searchRandom.next() * math.Pi * 2
			length := math.Sqrt(a.searchRandom.next()) * radius
			goal := point{
				X: center.X + math.Cos(angle)*length,
				Y: center.Y,
				Z: center.Z + math.Sin(angle)*length,
			}
			if fallback == nil {
				fallback = &goal
			}
			if !hasOrigin || scenarioDistance(origin, goal) > 1.5 {
				return &goal
			}
		}
		if hasOrigin && fallback != nil && scenarioDistance(origin, *fallback) <= 1 {
			return nil
		}
		return fallback
	}
	if area.Type == "waypoints" && len(area.Waypoints) > 0 {
		total := len(area.Waypoints)
		for checked := 0; checked < total; checked++ {
			goal := area.Waypoints[a.searchWaypoint%total]
			a.searchWaypoint = (a.searchWaypoint + 1) % total
			if !hasOrigin || scenarioDistance(origin, goal) > 1 {
				return &goal
			}
		}
	}
	return nil
}

func (a *attackUntilAction) applyTrustedEvent(
	ctx *scenarioActionContext,
	signal actionSignal,
	eventType string,
	payload map[string]any,
) bool {
	probeEvent := ctx.Step.Stop.ProbeEvent
	matchesProbe := probeEvent != "" && eventType == probeEvent
	if matchesProbe {
		a.probeEvents[probeEvent] = true
	}
	if eventType == "damage" || eventType == "damage_dealt" {
		a.serverEvidenceSeen = true
		a.damage += payloadPositiveFirst(payload, 1, "damage", "amount", "value")
		a.damageEvents++
		a.recordEvidence(signal, payload)
		return true
	}
	if eventType == "kill" || eventType == "entity_killed" {
		a.serverEvidenceSeen = true
		a.kills += int(payloadPositiveFirst(payload, 1, "count"))
		a.recordEvidence(signal, payload)
		return true
	}
	return matchesProbe
}

// observeClientEvidence 从客户端实体快照提取攻击后的可信证据。
// 怪物使用 metadata 生命值下降，玩家使用 hurt_animation 次数，均不依赖外部探针。
func (a *attackUntilAction) observeClientEvidence(ctx *scenarioActionContext, now int64) {
	if a.serverEvidenceSeen || a.clientAttackAttempts == 0 || !a.hasTargetEntityID {
		return
	}
	for _, entity := range ctx.Capabilities.entities() {
		if entity.ID != a.targetEntityID {
			continue
		}
		if entity.HealthKnown {
			if !a.hasTargetHealth {
				a.lastTargetHealth, a.hasTargetHealth = entity.Health, true
			} else if entity.Health < a.lastTargetHealth {
				delta := float64(a.lastTargetHealth - entity.Health)
				a.damage += delta
				a.damageEvents++
				a.recordLocalEvidence(now, 1)
				a.lastTargetHealth = entity.Health
			}
		} else {
			if !a.hasTargetHurtCount {
				a.lastTargetHurtCount, a.hasTargetHurtCount = entity.HurtCount, true
			} else if entity.HurtCount > a.lastTargetHurtCount {
				delta := entity.HurtCount - a.lastTargetHurtCount
				a.damage += float64(delta)
				a.damageEvents += delta
				a.recordLocalEvidence(now, delta)
				a.lastTargetHurtCount = entity.HurtCount
			}
		}
		if entity.Dead && !a.targetDead {
			a.kills++
			a.targetDead = true
			a.recordLocalEvidence(now, 1)
		}
		return
	}
}

func (a *attackUntilAction) recordLocalEvidence(now int64, events int) {
	if events <= 0 || a.evidenceWindowMS <= 0 {
		return
	}
	if !a.hasObservationStart {
		a.observationStart, a.hasObservationStart = now, true
		clear(a.windowCounts)
	}
	index := (now - a.observationStart) / a.evidenceWindowMS
	if index >= 0 {
		a.windowCounts[index] += events
	}
}

func (a *attackUntilAction) updateLocalEvidenceSatisfied(ctx *scenarioActionContext, now int64) {
	if ctx.Step.Stop.MinDamageEventsPerWindow <= 0 || ctx.Step.Stop.EvidenceWindowMS <= 0 || !a.hasObservationStart {
		return
	}
	windowCount := (now - a.observationStart) / ctx.Step.Stop.EvidenceWindowMS
	if windowCount <= 0 {
		return
	}
	satisfied := everyWindowSatisfied(a.windowCounts, windowCount, ctx.Step.Stop.MinDamageEventsPerWindow)
	a.evidenceSatisfied = &satisfied
}

func (a *attackUntilAction) startObservation(signal actionSignal, payload map[string]any) scenarioActionResult {
	startedAt, ok := eventTime(signal, payload, "observationStartUnixMs")
	if !ok {
		return actionRunning(nil, "observation-start 缺少可信时间")
	}
	a.observationStart, a.hasObservationStart = startedAt, true
	clear(a.windowCounts)
	a.evidenceSatisfied = nil
	result := actionRunning(a.result(), "")
	result.SignalAccepted = true
	return result
}

func (a *attackUntilAction) completeObservation(
	ctx *scenarioActionContext,
	signal actionSignal,
	payload map[string]any,
) scenarioActionResult {
	windowMS := ctx.Step.Stop.EvidenceWindowMS
	minimum := ctx.Step.Stop.MinDamageEventsPerWindow
	if windowMS <= 0 || minimum <= 0 || !a.hasObservationStart {
		result := actionFailed("ATTACK_ASSERTION_UNMET", "观察窗口缺少统一起点或证据配置", a.result())
		result.SignalAccepted = true
		return result
	}
	completeAt, ok := eventTime(signal, payload, "observationCompleteUnixMs")
	if !ok {
		return actionRunning(nil, "observation-complete 缺少可信时间")
	}
	windowCount := (completeAt - a.observationStart) / windowMS
	satisfied := windowCount > 0 && everyWindowSatisfied(a.windowCounts, windowCount, minimum)
	a.evidenceSatisfied = &satisfied
	var result scenarioActionResult
	trustedOK := satisfied && a.trustedSatisfied(ctx.Step)
	if trustedOK && a.activitySatisfied(ctx.Step) {
		result = actionSucceeded(a.result())
	} else if trustedOK {
		result = actionFailed("ATTACK_ACTIVITY_UNMET", "观察窗口结束时客户端攻击活跃度不足", a.result())
	} else {
		result = actionFailed("ATTACK_ASSERTION_UNMET", "观察窗口可信攻击证据不足", a.result())
	}
	result.SignalAccepted = true
	return result
}

func (a *attackUntilAction) recordEvidence(signal actionSignal, payload map[string]any) {
	if !a.hasObservationStart {
		return
	}
	occurredAt, ok := eventTime(signal, payload, "occurredAtUnixMs")
	if !ok {
		return
	}
	windowMS := a.evidenceWindowMS
	if windowMS <= 0 {
		windowMS = 1
	}
	index := (occurredAt - a.observationStart) / windowMS
	if index >= 0 {
		a.windowCounts[index]++
	}
}

func (a *attackUntilAction) trustedSatisfied(step scenarioStep) bool {
	stop := step.Stop
	conditions := make([]bool, 0, 4)
	if stop.DamageAtLeast > 0 {
		conditions = append(conditions, a.damage >= stop.DamageAtLeast)
	}
	if stop.KillsAtLeast > 0 {
		conditions = append(conditions, a.kills >= stop.KillsAtLeast)
	}
	if stop.ProbeEvent != "" {
		conditions = append(conditions, a.probeEvents[stop.ProbeEvent])
	}
	if stop.MinDamageEventsPerWindow > 0 {
		conditions = append(conditions, a.evidenceSatisfied != nil && *a.evidenceSatisfied)
	}
	if len(conditions) == 0 {
		return false
	}
	if stop.SuccessPolicy == "all" {
		for _, condition := range conditions {
			if !condition {
				return false
			}
		}
		return true
	}
	for _, condition := range conditions {
		if condition {
			return true
		}
	}
	return false
}

func hasTrustedAttackConditions(stop attackStop) bool {
	return stop.DamageAtLeast > 0 || stop.KillsAtLeast > 0 ||
		stop.ProbeEvent != "" || stop.MinDamageEventsPerWindow > 0
}

func (a *attackUntilAction) activitySatisfied(step scenarioStep) bool {
	minimum := step.Stop.MinClientAttackAttempts
	return minimum <= 0 || a.clientAttackAttempts >= minimum
}

// earlyCompletionSatisfied 只允许可信条件提前结束动作；仅配置
// minClientAttackAttempts 时仍须跑满 durationMs，避免长稳压测提前收尾。
func (a *attackUntilAction) earlyCompletionSatisfied(step scenarioStep) bool {
	return !requiresEvidenceComplete(step) &&
		hasTrustedAttackConditions(step.Stop) &&
		a.trustedSatisfied(step) &&
		a.activitySatisfied(step)
}

func (a *attackUntilAction) finishAtDeadline(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.LegacyDurationSuccess {
		return actionSucceeded(a.result())
	}
	trustedConfigured := hasTrustedAttackConditions(ctx.Step.Stop)
	if trustedConfigured && !a.trustedSatisfied(ctx.Step) {
		return actionFailed("ATTACK_ASSERTION_UNMET", "攻击截止时可信条件未满足", a.result())
	}
	if !a.activitySatisfied(ctx.Step) {
		return actionFailed("ATTACK_ACTIVITY_UNMET", "攻击截止时客户端攻击活跃度不足", a.result())
	}
	if !trustedConfigured && ctx.Step.Stop.MinClientAttackAttempts <= 0 {
		return actionFailed("ATTACK_ASSERTION_UNMET", "攻击截止时可信条件未满足", a.result())
	}
	return actionSucceeded(a.result())
}

type attackActionResult struct {
	TargetEntityID         *int32        `json:"targetEntityId,omitempty"`
	TrustedDamage          float64       `json:"trustedDamage"`
	TrustedKills           int           `json:"trustedKills"`
	TrustedDamageEvents    int           `json:"trustedDamageEvents"`
	TargetDead             bool          `json:"targetDead"`
	AttackAttemptsByTarget map[int32]int `json:"attackAttemptsByTarget,omitempty"`
	ClientAttackAttempts   int           `json:"clientAttackAttempts"`
	RespawnCount           int           `json:"respawnCount"`
	ReacquireCount         int           `json:"reacquireCount"`
	PathfinderGoals        int           `json:"pathfinderGoals"`
	EvidenceSatisfied      *bool         `json:"evidenceSatisfied,omitempty"`
}

func (a *attackUntilAction) result() attackActionResult {
	result := attackActionResult{
		TrustedDamage:          a.damage,
		TrustedKills:           a.kills,
		TrustedDamageEvents:    a.damageEvents,
		TargetDead:             a.targetDead,
		AttackAttemptsByTarget: a.attemptsByTarget,
		ClientAttackAttempts:   a.clientAttackAttempts,
		RespawnCount:           a.respawnCount,
		ReacquireCount:         a.reacquireCount,
		PathfinderGoals:        a.pathfinderGoals,
		EvidenceSatisfied:      a.evidenceSatisfied,
	}
	if a.hasTargetEntityID {
		id := a.targetEntityID
		result.TargetEntityID = &id
	}
	return result
}

func (a *attackUntilAction) cancel(*scenarioActionContext, string) {}
func (a *attackUntilAction) dispose()                              {}

type respawnAndRejoinAction struct {
	spawnSequence int64
	lastRespawnAt int64
	respawnSent   bool
}

// respawnRetryIntervalMS 重生请求重发间隔：服务端只在收到
// client_command 后才重生，丢包时无重发会永久等待到步骤超时。
const respawnRetryIntervalMS = 2000

func (a *respawnAndRejoinAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if ctx.Step.EntryStepID == "" {
		return invalidScenarioStep("respawn_and_rejoin 缺少 entryStepId")
	}
	a.spawnSequence = ctx.Capabilities.spawnEventSeq()
	if ctx.Capabilities.isDead() {
		a.respawnSent, a.lastRespawnAt = true, ctx.StartedAt
		ctx.Capabilities.respawn()
	}
	return actionRunning(map[string]any{"wait": "respawn", "entryStepId": ctx.Step.EntryStepID}, "")
}

func (a *respawnAndRejoinAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if ctx.RunDeadline != nil && now >= *ctx.RunDeadline {
		return actionFailed("ACTION_CANCELLED", "运行总截止时间已到", nil)
	}
	if ctx.Capabilities.isDead() && (!a.respawnSent || now-a.lastRespawnAt >= respawnRetryIntervalMS) {
		a.respawnSent, a.lastRespawnAt = true, now
		ctx.Capabilities.respawn()
	}
	spawned := ctx.Capabilities.spawnEventSeq() > a.spawnSequence
	if !spawned || ctx.Capabilities.isDead() || !ctx.Capabilities.isSpawned() {
		return actionRunning(map[string]any{"wait": "respawn"}, "")
	}
	result := actionSucceeded(map[string]any{"respawned": true, "entryStepId": ctx.Step.EntryStepID})
	result.JumpToStepID = ctx.Step.EntryStepID
	return result
}

func (a *respawnAndRejoinAction) cancel(*scenarioActionContext, string) {}
func (a *respawnAndRejoinAction) dispose()                              {}

type unsupportedAction struct{ stepType string }

func (a *unsupportedAction) start(*scenarioActionContext) scenarioActionResult {
	return invalidScenarioStep(fmt.Sprintf("未实现动作类型 %s", a.stepType))
}

func (a *unsupportedAction) tick(*scenarioActionContext, int64) scenarioActionResult {
	return invalidScenarioStep(fmt.Sprintf("未实现动作类型 %s", a.stepType))
}

func (a *unsupportedAction) cancel(*scenarioActionContext, string) {}
func (a *unsupportedAction) dispose()                              {}

func validateAttack(step scenarioStep) string {
	if step.Stop.DurationMS <= 0 || step.AttackIntervalMS <= 0 {
		return "attack_until 攻击间隔或 duration 无效"
	}
	if len([]rune(step.Selector.NameRegex)) > 128 {
		return "selector.nameRegex 过长"
	}
	if step.Selector.NameRegex != "" {
		if _, err := regexp.Compile(step.Selector.NameRegex); err != nil {
			return "selector.nameRegex 无法编译"
		}
	}
	return ""
}

func selectScenarioEntity(ctx *scenarioActionContext, selector entitySelector) (scenarioEntity, bool, string) {
	var compiled *regexp.Regexp
	if selector.NameRegex != "" {
		if selector.re == nil {
			re, err := regexp.Compile(selector.NameRegex)
			if err != nil {
				return scenarioEntity{}, false, "selector.nameRegex 无法编译"
			}
			selector.re = re
		}
		compiled = selector.re
	}
	origin, hasOrigin := ctx.Capabilities.getPosition()
	matches := make([]scenarioEntity, 0)
	for _, entity := range ctx.Capabilities.entities() {
		if scenarioEntityMatches(entity, selector, compiled, origin, hasOrigin) {
			matches = append(matches, entity)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return compareScenarioEntities(ctx, matches[i], matches[j], selector.Priority, origin, hasOrigin) < 0
	})
	if len(matches) == 0 {
		return scenarioEntity{}, false, ""
	}
	return matches[0], true, ""
}

func scenarioEntityMatches(
	entity scenarioEntity,
	selector entitySelector,
	compiled *regexp.Regexp,
	origin point,
	hasOrigin bool,
) bool {
	if !scenarioEntityAlive(entity) {
		return false
	}
	kind := strings.ToLower(selector.Kind)
	entityKind := strings.ToLower(entity.Kind)
	if entityKind == "" {
		entityKind = strings.ToLower(entity.Type)
	}
	switch kind {
	case "", "any", "living":
	case "player":
		if entityKind != "player" {
			return false
		}
	case "hostile", "monster":
		if entityKind != "hostile" {
			return false
		}
	case "passive", "animal":
		if entityKind != "passive" {
			return false
		}
	case "mob":
		if entityKind == "player" {
			return false
		}
	default:
		if entityKind != kind {
			return false
		}
	}
	if len(selector.Types) > 0 {
		found := false
		entityType := normalizeScenarioEntityType(entity.Type)
		for _, item := range selector.Types {
			if normalizeScenarioEntityType(item) == entityType {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if compiled != nil && !compiled.MatchString(entity.Name) {
		return false
	}
	if selector.Radius != nil {
		if !hasOrigin || scenarioDistance(origin, entity.Position) > *selector.Radius {
			return false
		}
	}
	return true
}

func normalizeScenarioEntityType(value string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "minecraft:")
}

func compareScenarioEntities(
	ctx *scenarioActionContext,
	left, right scenarioEntity,
	priority string,
	origin point,
	hasOrigin bool,
) int {
	if priority == "random" {
		leftScore := scenarioStableEntityScore(ctx, left)
		rightScore := scenarioStableEntityScore(ctx, right)
		if leftScore != rightScore {
			if leftScore < rightScore {
				return -1
			}
			return 1
		}
	}
	if priority == "lowest_health" {
		leftHealth := math.Inf(1)
		if left.HealthKnown {
			leftHealth = float64(left.Health)
		}
		rightHealth := math.Inf(1)
		if right.HealthKnown {
			rightHealth = float64(right.Health)
		}
		if leftHealth != rightHealth {
			if leftHealth < rightHealth {
				return -1
			}
			return 1
		}
	}
	leftDistance, rightDistance := math.Inf(1), math.Inf(1)
	if hasOrigin {
		leftDistance = scenarioDistance(origin, left.Position)
		rightDistance = scenarioDistance(origin, right.Position)
	}
	if leftDistance != rightDistance {
		if leftDistance < rightDistance {
			return -1
		}
		return 1
	}
	return strings.Compare(scenarioEntityIDString(left.ID), scenarioEntityIDString(right.ID))
}

func scenarioStableEntityScore(ctx *scenarioActionContext, entity scenarioEntity) uint32 {
	return scenarioHashSeed(fmt.Sprintf("%d|%d|%s|%s", ctx.Seed, ctx.BotOrdinal, ctx.Step.ID, scenarioEntityIDString(entity.ID)))
}

func scenarioEntityAlive(entity scenarioEntity) bool {
	return !entity.Dead && (!entity.HealthKnown || entity.Health > 0)
}

func requiresEvidenceComplete(step scenarioStep) bool {
	return step.Stop.MinDamageEventsPerWindow > 0
}

func everyWindowSatisfied(counts map[int64]int, windowCount int64, minimum int) bool {
	for index := int64(0); index < windowCount; index++ {
		if counts[index] < minimum {
			return false
		}
	}
	return true
}

func eventTime(signal actionSignal, payload map[string]any, field string) (int64, bool) {
	if value, ok := payloadInt64(payload, field); ok {
		return value, true
	}
	if signal.ObservedAt != 0 {
		return signal.ObservedAt, true
	}
	return 0, false
}

func maxPathFailures(step scenarioStep) int {
	if step.MaxPathFailures <= 0 {
		return 3
	}
	return step.MaxPathFailures
}

func payloadInt64(payload map[string]any, key string) (int64, bool) {
	value, exists := payload[key]
	if !exists || value == nil {
		return 0, false
	}
	number, ok := scenarioNumber(value)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return int64(number), true
}

func payloadPositiveFirst(payload map[string]any, fallback float64, keys ...string) float64 {
	for _, key := range keys {
		value, exists := payload[key]
		if !exists || value == nil {
			continue
		}
		number, ok := scenarioNumber(value)
		if ok && !math.IsNaN(number) && !math.IsInf(number, 0) && number >= 0 {
			return number
		}
		return fallback
	}
	return fallback
}

func scenarioNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case uint:
		return float64(number), true
	case uint32:
		return float64(number), true
	case uint64:
		return float64(number), true
	case json.Number:
		parsed, err := number.Float64()
		return parsed, err == nil
	}
	return 0, false
}

func structuredErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		code := coded.ErrorCode()
		if validStructuredCode(code) {
			return code
		}
	}
	return "ACTION_INTERNAL_ERROR"
}

func validStructuredCode(code string) bool {
	if len(code) < 3 || len(code) > 64 || code[0] < 'A' || code[0] > 'Z' {
		return false
	}
	for _, ch := range code {
		if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '_' {
			return false
		}
	}
	return true
}

type scenarioHashRandom struct {
	state uint32
}

type scenarioRandom = scenarioHashRandom

func newScenarioRandom(seed string) *scenarioRandom {
	return &scenarioRandom{state: scenarioHashSeed(seed)}
}

func (r *scenarioRandom) next() float64 {
	r.state += 0x6D2B79F5
	value := r.state
	value = (value ^ (value >> 15)) * (value | 1)
	value ^= value + (value^(value>>7))*(value|61)
	return float64(value^(value>>14)) / 4294967296.0
}

func (r *scenarioRandom) intRange(minimum, maximum int) int {
	if maximum <= minimum {
		return minimum
	}
	return minimum + int(math.Floor(r.next()*float64(maximum-minimum+1)))
}

func scenarioHashSeed(value string) uint32 {
	hash := uint32(2166136261)
	for _, unit := range utf16.Encode([]rune(value)) {
		hash ^= uint32(unit)
		hash *= 16777619
	}
	return hash
}

type botScenarioCapabilities struct {
	mu              sync.Mutex
	instance        *jmBotInstance
	endedReason     string
	goal            *scenarioPathfinderGoal
	goalStartedAt   int64
	lastProgressAt  int64
	lastPosition    point
	hasLastPosition bool
	events          scenarioPathfinderEvents
}

func newBotScenarioCapabilities(instance *jmBotInstance) *botScenarioCapabilities {
	return &botScenarioCapabilities{instance: instance}
}

func (c *botScenarioCapabilities) now() int64 {
	return time.Now().UnixMilli()
}

func (c *botScenarioCapabilities) bot() *bot.Bot {
	if c.instance == nil {
		return nil
	}
	return c.instance.b
}

func (c *botScenarioCapabilities) isSpawned() bool {
	b := c.bot()
	return b != nil && b.IsSpawned()
}

func (c *botScenarioCapabilities) connectionEndReason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.endedReason
}

func (c *botScenarioCapabilities) setConnectionEndReason(reason string) {
	c.mu.Lock()
	c.endedReason = reason
	c.mu.Unlock()
}

func (c *botScenarioCapabilities) getPosition() (point, bool) {
	b := c.bot()
	if b == nil || !b.IsSpawned() {
		return point{}, false
	}
	state := b.State()
	return point{X: state.X, Y: state.Y, Z: state.Z}, true
}

func (c *botScenarioCapabilities) setPathfinderGoal(goal scenarioPathfinderGoal) scenarioPathfinderResult {
	b := c.bot()
	if b == nil || !b.IsSpawned() {
		return scenarioPathfinderResult{Status: "unavailable"}
	}
	position, _ := c.getPosition()
	now := c.now()
	c.mu.Lock()
	copyGoal := goal
	c.goal = &copyGoal
	c.goalStartedAt = now
	c.lastProgressAt = now
	c.lastPosition, c.hasLastPosition = position, true
	c.mu.Unlock()
	b.WalkToward(goal.Position.X, goal.Position.Z, goal.Radius, false)
	return scenarioPathfinderResult{Status: "set"}
}

func (c *botScenarioCapabilities) clearPathfinderGoal() {
	c.mu.Lock()
	hadGoal := c.goal != nil
	c.goal = nil
	c.hasLastPosition = false
	c.mu.Unlock()
	if hadGoal {
		if b := c.bot(); b != nil {
			b.StopMoving()
		}
	}
}

func (c *botScenarioCapabilities) pathfinderEvents() scenarioPathfinderEvents {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.events
}

func (c *botScenarioCapabilities) tickCapabilities(now int64) {
	b := c.bot()
	if b == nil || !b.IsSpawned() {
		return
	}
	state := b.State()
	position := point{X: state.X, Y: state.Y, Z: state.Z}
	c.mu.Lock()
	goal := c.goal
	if goal == nil {
		c.mu.Unlock()
		return
	}
	if scenarioGoalReached(position, goal.Position, goal.Radius) {
		c.events.GoalReached++
		c.goal = nil
		c.hasLastPosition = false
		c.mu.Unlock()
		b.StopMoving()
		return
	}
	if !c.hasLastPosition || scenarioDistance(position, c.lastPosition) > 0.5 {
		c.lastPosition, c.hasLastPosition = position, true
		c.lastProgressAt = now
	}
	if now-c.lastProgressAt >= 3000 {
		c.events.PathFailed++
		c.lastProgressAt = now
	}
	target := *goal
	c.mu.Unlock()
	b.WalkToward(target.Position.X, target.Position.Z, target.Radius, false)
}

func (c *botScenarioCapabilities) entities() []scenarioEntity {
	b := c.bot()
	if b == nil || b.Entities == nil {
		return nil
	}
	self := b.OwnEntityID()
	entities := make([]scenarioEntity, 0)
	b.Entities.Range(func(entity *bot.Entity) {
		if entity == nil || entity.ID == self {
			return
		}
		kind := "other"
		if entity.IsPlayer {
			kind = "player"
		} else if entity.Hostile() {
			kind = "hostile"
		} else if entity.Kind == data.EntityMob {
			kind = "passive"
		}
		entities = append(entities, scenarioEntity{
			ID:          entity.ID,
			Kind:        kind,
			Type:        strings.ToLower(entity.TypeName),
			Name:        entity.Name,
			Health:      entity.Health,
			HealthKnown: entity.HealthKnown,
			Dead:        entity.Dead || entity.HealthKnown && entity.Health <= 0,
			Position:    point{X: entity.X, Y: entity.Y, Z: entity.Z},
			HurtCount:   entity.HurtCount,
		})
	})
	return entities
}

func (c *botScenarioCapabilities) health() (float32, bool) {
	b := c.bot()
	if b == nil {
		return 0, false
	}
	state := b.State()
	return state.Health, state.HealthKnown
}

func (c *botScenarioCapabilities) attack(entityID int32) bool {
	b := c.bot()
	if b == nil {
		return false
	}
	return b.AttackNow(entityID)
}

func (c *botScenarioCapabilities) isDead() bool {
	b := c.bot()
	if b == nil {
		return false
	}
	state := b.State()
	return state.HealthKnown && state.Health <= 0
}

func (c *botScenarioCapabilities) respawn() {
	if b := c.bot(); b != nil {
		_ = b.Respawn()
	}
}

func (c *botScenarioCapabilities) spawnEventSeq() int64 {
	if b := c.bot(); b != nil {
		return b.SpawnEventSeq()
	}
	return 0
}

func (c *botScenarioCapabilities) chat(message string) error {
	b := c.bot()
	if b == nil || !b.IsSpawned() {
		return botChatNotReadyError{message: "聊天通道尚未就绪（连接未进入 PLAY 状态），无法发送命令"}
	}
	return b.Chat(message)
}

// vanillaOp 原版操作面：参数与分发由 bot.VanillaOp 统一校验。
func (c *botScenarioCapabilities) vanillaOp(name string, args json.RawMessage) (any, error) {
	b := c.bot()
	if b == nil {
		return nil, fmt.Errorf("Bot 未连接")
	}
	return b.VanillaOp(name, args)
}

type botChatNotReadyError struct{ message string }

func (e botChatNotReadyError) Error() string     { return e.message }
func (e botChatNotReadyError) ErrorCode() string { return "CHAT_NOT_READY" }

type legacyBehaviorAction struct {
	instance   *jmBotInstance
	step       scenarioStep
	ctx        context.Context
	cancelFunc context.CancelFunc
	done       chan struct{}
	started    bool
	errMu      sync.Mutex
	err        error
}

func newLegacyBehaviorAction(instance *jmBotInstance, step scenarioStep) scenarioAction {
	return &legacyBehaviorAction{instance: instance, step: step}
}

func (a *legacyBehaviorAction) start(ctx *scenarioActionContext) scenarioActionResult {
	if a.instance == nil || a.instance.b == nil {
		return invalidScenarioStep("legacy_behavior 需要已连接 Bot")
	}
	a.ctx, a.cancelFunc = context.WithCancel(a.instance.ctx)
	a.done = make(chan struct{})
	a.started = true
	b := a.instance.b
	plan := a.step.legacy
	go func() {
		defer close(a.done)
		err := runBehavior(a.ctx, b, plan, nil, nil)
		if a.ctx.Err() == nil && err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			a.errMu.Lock()
			a.err = err
			a.errMu.Unlock()
		}
	}()
	return actionRunning(nil, "")
}

func (a *legacyBehaviorAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if !a.started {
		return invalidScenarioStep("legacy behavior 尚未启动")
	}
	select {
	case <-a.done:
		a.errMu.Lock()
		err := a.err
		a.errMu.Unlock()
		if err != nil {
			return actionFailed("ACTION_INTERNAL_ERROR", err.Error(), nil)
		}
	default:
	}
	if now-ctx.StartedAt >= a.step.DurationMS {
		return actionSucceeded(map[string]any{"behavior": a.step.legacy.name})
	}
	return actionRunning(nil, "")
}

func (a *legacyBehaviorAction) cancel(*scenarioActionContext, string) {
	a.stop()
}

func (a *legacyBehaviorAction) dispose() {
	a.stop()
}

func (a *legacyBehaviorAction) stop() {
	if !a.started {
		return
	}
	a.started = false
	a.cancelFunc()
	if a.done != nil {
		<-a.done
	}
}
