package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcpe/mcbot/bot"
)

const (
	maxScheduleOccurrenceAttempts = 3
	scheduleTombstoneTTLMS        = 30 * 60 * 1000
	scheduleTombstoneCapacity     = 10_000
)

type scheduleKey struct {
	RunUUID       string `json:"runUuid"`
	BotUUID       string `json:"botUuid"`
	Generation    int64  `json:"generation"`
	StepID        string `json:"stepId"`
	ScheduleRunID string `json:"scheduleRunId"`
}

type occurrenceKey struct {
	CommandID  string `json:"commandId"`
	Occurrence int64  `json:"occurrence"`
}

type occurrence struct {
	occurrenceKey
	BaseAtMS       int64  `json:"baseAtMs"`
	JitterOffsetMS int64  `json:"jitterOffsetMs"`
	ActionRunID    string `json:"actionRunId"`
	Command        string `json:"command"`
}

type scheduleRequest struct {
	scheduleKey
	RunID                 string          `json:"runId"`
	CorrelationToken      string          `json:"correlationToken"`
	StartMode             string          `json:"startMode"`
	ScheduleStartAtUnixMS int64           `json:"scheduleStartAtUnixMs"`
	BarrierKey            string          `json:"barrierKey"`
	RunDeadlineUnixMS     int64           `json:"runDeadlineUnixMs"`
	JitterSeed            string          `json:"jitterSeed"`
	SkipOccurrences       []occurrenceKey `json:"skipOccurrences"`
	ReleaseAtUnixMS       int64           `json:"releaseAtUnixMs"`
	Plan                  struct {
		DurationMS  int64        `json:"durationMs"`
		JitterMS    int64        `json:"jitterMs"`
		Occurrences []occurrence `json:"occurrences"`
	} `json:"plan"`
}

type scheduleReceipt struct {
	ScheduleRunID    string `json:"scheduleRunId"`
	Accepted         bool   `json:"accepted"`
	AlreadyReleased  bool   `json:"alreadyReleased,omitempty"`
	AlreadyCancelled bool   `json:"alreadyCancelled,omitempty"`
	ErrorCode        string `json:"errorCode,omitempty"`
	Error            string `json:"error,omitempty"`
}

type attemptError struct {
	Attempt          int64  `json:"attempt"`
	ErrorCode        string `json:"errorCode"`
	Message          string `json:"message"`
	ObservedAtUnixMS int64  `json:"observedAtUnixMs"`
}

type scheduleResult struct {
	scheduleKey
	occurrenceKey
	RunID            string         `json:"runId"`
	CorrelationToken string         `json:"correlationToken"`
	ActionRunID      string         `json:"actionRunId"`
	Attempt          int64          `json:"attempt"`
	DurationMS       int64          `json:"durationMs"`
	ObservedAtUnixMS int64          `json:"observedAtUnixMs"`
	Status           string         `json:"status"`
	PlannedAtUnixMS  *int64         `json:"plannedAtUnixMs"`
	SentAtUnixMS     *int64         `json:"sentAtUnixMs"`
	ErrorCode        string         `json:"errorCode,omitempty"`
	Message          string         `json:"message,omitempty"`
	AttemptErrors    []attemptError `json:"attemptErrors"`
}

type scheduledOccurrence struct {
	occurrence
	plannedAtUnixMS  int64
	hasPlanned       bool
	status           string
	attempt          int64
	durationMS       int64
	observedAtUnixMS int64
	sentAtUnixMS     *int64
	attemptErrors    []attemptError
	skip             bool
}

type runningSchedule struct {
	key                   scheduleKey
	runID                 string
	correlationToken      string
	startMode             string
	barrierKey            string
	jitterSeed            string
	scheduleStartAtUnixMS int64
	releaseAtUnixMS       int64
	releaseAtSet          bool
	runDeadlineUnixMS     int64
	occurrences           []*scheduledOccurrence
	state                 string
	cancelRequested       bool
	inflight              bool
	started               bool
	requestFingerprint    string
	wake                  chan struct{}
	done                  chan struct{}
	doneClosed            bool
}

type scheduleOutcome struct {
	status        string
	attempt       int64
	durationMS    int64
	observedAtMS  int64
	sentAtMS      *int64
	attemptErrors []attemptError
	errorCode     string
	message       string
}

var uuidFormat = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var commandIDFormat = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
var seedFormat = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})$`)

func (rt *jmRuntime) nowMilli() int64 {
	if rt.nowFn != nil {
		return rt.nowFn()
	}
	return time.Now().UnixMilli()
}

func (rt *jmRuntime) sleepFor(d time.Duration) {
	if rt.sleepFn != nil {
		rt.sleepFn(d)
		return
	}
	time.Sleep(d)
}

func scheduleTombstoneKey(key scheduleKey) string {
	return key.RunUUID + "\x00" + strings.ToLower(key.BotUUID) + "\x00" +
		strconv.FormatInt(key.Generation, 10) + "\x00" + key.ScheduleRunID
}

func validateScheduleRequest(q scheduleRequest) (map[occurrenceKey]bool, error) {
	if !uuidFormat.MatchString(q.RunUUID) {
		return nil, fmt.Errorf("runUuid 非法")
	}
	if !uuidFormat.MatchString(q.BotUUID) {
		return nil, fmt.Errorf("botUuid 非法")
	}
	if !uuidFormat.MatchString(q.ScheduleRunID) {
		return nil, fmt.Errorf("scheduleRunId 非法")
	}
	if q.Generation <= 0 {
		return nil, fmt.Errorf("generation 非法")
	}
	if q.StepID == "" {
		return nil, fmt.Errorf("stepId 必填")
	}
	if q.CorrelationToken == "" {
		return nil, fmt.Errorf("correlationToken 必填")
	}
	if !seedFormat.MatchString(q.JitterSeed) {
		return nil, fmt.Errorf("jitterSeed 非法")
	}
	if q.Plan.DurationMS < 1 || q.Plan.DurationMS > 86_400_000 {
		return nil, fmt.Errorf("durationMs 越界")
	}
	if q.Plan.JitterMS < 0 || q.Plan.JitterMS > min(int64(60_000), q.Plan.DurationMS) {
		return nil, fmt.Errorf("jitterMs 越界")
	}
	switch q.StartMode {
	case "absolute":
		if q.ScheduleStartAtUnixMS <= 0 {
			return nil, fmt.Errorf("absolute 模式 scheduleStartAtUnixMs 必填")
		}
	case "barrier":
		if q.BarrierKey == "" {
			return nil, fmt.Errorf("barrier 模式 barrierKey 必填")
		}
	default:
		return nil, fmt.Errorf("startMode 非法")
	}
	if len(q.Plan.Occurrences) == 0 {
		return nil, fmt.Errorf("occurrence 不能为空")
	}
	skip := make(map[occurrenceKey]bool, len(q.Plan.Occurrences))
	for _, occ := range q.Plan.Occurrences {
		if !commandIDFormat.MatchString(occ.CommandID) || len(occ.CommandID) > 64 {
			return nil, fmt.Errorf("commandId 非法 %s", occ.CommandID)
		}
		if occ.Occurrence < 0 {
			return nil, fmt.Errorf("occurrence 非法")
		}
		if occ.BaseAtMS < 0 || occ.BaseAtMS > q.Plan.DurationMS {
			return nil, fmt.Errorf("baseAtMs 越界")
		}
		if !uuidFormat.MatchString(occ.ActionRunID) {
			return nil, fmt.Errorf("actionRunId 非法")
		}
		if len(occ.Command) == 0 || len(occ.Command) > 1024 || !utf8.ValidString(occ.Command) ||
			strings.IndexFunc(occ.Command, func(r rune) bool { return r <= 0x1f || r == 0x7f }) >= 0 {
			return nil, fmt.Errorf("command 文本越界或含控制字符")
		}
		key := occ.occurrenceKey
		if _, seen := skip[key]; seen {
			return nil, fmt.Errorf("occurrence 重复")
		}
		skip[key] = false
	}
	for _, key := range q.SkipOccurrences {
		if _, ok := skip[key]; !ok {
			return nil, fmt.Errorf("skipOccurrence 引用不存在 %s/%d", key.CommandID, key.Occurrence)
		}
		skip[key] = true
	}
	return skip, nil
}

func (rt *jmRuntime) schedule(op string, q scheduleRequest) scheduleReceipt {
	rt.mu.Lock()
	result, events, starts := rt.dispatchScheduleLocked(op, q)
	rt.mu.Unlock()
	for _, entry := range starts {
		go rt.runScheduleLoop(entry)
	}
	for _, event := range events {
		rt.sink.Scheduled(event)
	}
	return result
}

func scheduleFailure(q scheduleRequest, code, message string) scheduleReceipt {
	return scheduleReceipt{
		ScheduleRunID: q.ScheduleRunID,
		ErrorCode:     code,
		Error:         message,
	}
}

func (rt *jmRuntime) dispatchScheduleLocked(op string, q scheduleRequest) (scheduleReceipt, []scheduleResult, []*runningSchedule) {
	now := rt.nowMilli()
	switch op {
	case "command-schedule":
		rt.pruneTombstonesLocked(now)
		tombKey := scheduleTombstoneKey(q.scheduleKey)
		if _, cancelled := rt.tombstones[tombKey]; cancelled {
			return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true, AlreadyCancelled: true}, nil, nil
		}
		if q.RunDeadlineUnixMS <= now {
			return scheduleFailure(q, "COMMAND_DEADLINE_EXCEEDED", "运行 deadline 已过"), nil, nil
		}
		skip, err := validateScheduleRequest(q)
		if err != nil {
			return scheduleFailure(q, "COMMAND_ARGUMENT_INVALID", err.Error()), nil, nil
		}
		if rt.shuttingDown {
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "调度器正在关闭"), nil, nil
		}
		fingerprint, err := scheduleRequestFingerprint(q, skip)
		if err != nil {
			return scheduleFailure(q, "COMMAND_ARGUMENT_INVALID", err.Error()), nil, nil
		}
		if existing := rt.schedules[q.ScheduleRunID]; existing != nil &&
			existing.state != "cancelled" && existing.state != "finished" {
			if existing.requestFingerprint == fingerprint &&
				(existing.state == "prepared" || existing.state == "released") {
				return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true}, nil, nil
			}
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "scheduleRunId 已存在活动计划"), nil, nil
		}
		delete(rt.schedules, q.ScheduleRunID)
		state := "released"
		if q.StartMode == "barrier" {
			state = "prepared"
		}
		entry := &runningSchedule{
			key:                   q.scheduleKey,
			runID:                 q.RunID,
			correlationToken:      q.CorrelationToken,
			startMode:             q.StartMode,
			barrierKey:            q.BarrierKey,
			jitterSeed:            q.JitterSeed,
			scheduleStartAtUnixMS: q.ScheduleStartAtUnixMS,
			runDeadlineUnixMS:     q.RunDeadlineUnixMS,
			state:                 state,
			requestFingerprint:    fingerprint,
			wake:                  make(chan struct{}, 1),
			done:                  make(chan struct{}),
		}
		entry.occurrences = make([]*scheduledOccurrence, 0, len(q.Plan.Occurrences))
		for _, occ := range q.Plan.Occurrences {
			entry.occurrences = append(entry.occurrences, &scheduledOccurrence{
				occurrence:    occ,
				status:        "pending",
				attemptErrors: []attemptError{},
				skip:          skip[occ.occurrenceKey],
			})
		}
		rt.schedules[q.ScheduleRunID] = entry
		var starts []*runningSchedule
		if entry.state == "released" {
			rt.activateScheduleLocked(entry)
			entry.started = true
			starts = append(starts, entry)
		}
		return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true}, nil, starts

	case "command-schedule-release":
		entry := rt.schedules[q.ScheduleRunID]
		if entry == nil {
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "计划不存在或已结束"), nil, nil
		}
		if entry.barrierKey != q.BarrierKey {
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "barrierKey 不匹配"), nil, nil
		}
		if entry.state == "cancelled" || entry.state == "finished" {
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "计划已结束"), nil, nil
		}
		if entry.state == "released" {
			if entry.releaseAtSet && entry.releaseAtUnixMS == q.ReleaseAtUnixMS {
				return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true, AlreadyReleased: true}, nil, nil
			}
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "同一计划使用不同 releaseAt"), nil, nil
		}
		if entry.state != "prepared" {
			return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "计划状态不允许释放"), nil, nil
		}
		if q.ReleaseAtUnixMS <= 0 || q.ReleaseAtUnixMS >= entry.runDeadlineUnixMS {
			return scheduleFailure(q, "COMMAND_DEADLINE_EXCEEDED", "releaseAt 非法"), nil, nil
		}
		entry.state = "released"
		entry.scheduleStartAtUnixMS = q.ReleaseAtUnixMS
		entry.releaseAtUnixMS = q.ReleaseAtUnixMS
		entry.releaseAtSet = true
		rt.activateScheduleLocked(entry)
		entry.started = true
		return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true}, nil, []*runningSchedule{entry}

	case "command-schedule-cancel":
		rt.pruneTombstonesLocked(now)
		tombKey := scheduleTombstoneKey(q.scheduleKey)
		if _, cancelled := rt.tombstones[tombKey]; cancelled {
			return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true, AlreadyCancelled: true}, nil, nil
		}
		rt.recordTombstoneLocked(tombKey, now)
		entry := rt.schedules[q.ScheduleRunID]
		if entry == nil {
			return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true, AlreadyCancelled: true}, nil, nil
		}
		if entry.state == "cancelled" || entry.state == "finished" {
			return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true, AlreadyCancelled: true}, nil, nil
		}
		entry.cancelRequested = true
		entry.state = "cancelling"
		events := rt.cancelPendingScheduleLocked(entry, now)
		if !entry.started {
			entry.state = "cancelled"
			rt.deleteScheduleLocked(entry)
			rt.closeScheduleDoneLocked(entry)
		} else {
			rt.notifyScheduleLocked(entry)
		}
		return scheduleReceipt{ScheduleRunID: q.ScheduleRunID, Accepted: true}, events, nil

	default:
		return scheduleFailure(q, "COMMAND_SCHEDULE_REJECTED", "未知计划操作"), nil, nil
	}
}

func scheduleRequestFingerprint(q scheduleRequest, skip map[occurrenceKey]bool) (string, error) {
	canonical := q
	canonical.SkipOccurrences = make([]occurrenceKey, 0, len(skip))
	for key, skipped := range skip {
		if skipped {
			canonical.SkipOccurrences = append(canonical.SkipOccurrences, key)
		}
	}
	sort.Slice(canonical.SkipOccurrences, func(i, j int) bool {
		if canonical.SkipOccurrences[i].CommandID != canonical.SkipOccurrences[j].CommandID {
			return canonical.SkipOccurrences[i].CommandID < canonical.SkipOccurrences[j].CommandID
		}
		return canonical.SkipOccurrences[i].Occurrence < canonical.SkipOccurrences[j].Occurrence
	})
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("序列化命令计划指纹失败: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (rt *jmRuntime) activateScheduleLocked(entry *runningSchedule) {
	start := entry.scheduleStartAtUnixMS
	sort.SliceStable(entry.occurrences, func(i, j int) bool {
		left, right := entry.occurrences[i], entry.occurrences[j]
		leftAt := start + left.BaseAtMS + left.JitterOffsetMS
		rightAt := start + right.BaseAtMS + right.JitterOffsetMS
		if leftAt != rightAt {
			return leftAt < rightAt
		}
		if left.Occurrence != right.Occurrence {
			return left.Occurrence < right.Occurrence
		}
		return left.CommandID < right.CommandID
	})
	previous := start
	limit := entry.runDeadlineUnixMS - 1
	for _, occ := range entry.occurrences {
		planned := max(start+occ.BaseAtMS+occ.JitterOffsetMS, previous)
		planned = min(planned, limit)
		occ.plannedAtUnixMS = planned
		occ.hasPlanned = true
		previous = planned
	}
}

func (rt *jmRuntime) runScheduleLoop(entry *runningSchedule) {
	defer rt.finishSchedule(entry)
	for {
		rt.mu.Lock()
		if entry.cancelRequested || entry.state != "released" || rt.shuttingDown {
			rt.mu.Unlock()
			return
		}
		occ := nextPendingScheduleOccurrence(entry)
		if occ == nil {
			rt.mu.Unlock()
			return
		}
		now := rt.nowMilli()
		if now < occ.plannedAtUnixMS {
			wait := time.Duration(occ.plannedAtUnixMS-now) * time.Millisecond
			rt.mu.Unlock()
			waitScheduleSignal(entry, wait)
			continue
		}
		if now >= entry.runDeadlineUnixMS {
			outcome := scheduleOutcome{
				status: "timed_out", attempt: 1, observedAtMS: now,
				attemptErrors: []attemptError{},
				errorCode:     "COMMAND_DEADLINE_EXCEEDED", message: "运行 deadline 已到",
			}
			rt.applyScheduleOutcomeLocked(entry, occ, outcome)
			result := scheduleResultFor(entry, occ, outcome)
			rt.mu.Unlock()
			rt.sink.Scheduled(result)
			continue
		}
		entry.inflight = true
		occ.status = "inflight"
		command := occ.Command
		botUUID := entry.key.BotUUID
		deadline := entry.runDeadlineUnixMS
		rt.mu.Unlock()

		outcome := rt.executeScheduleOccurrence(command, botUUID, deadline)

		rt.mu.Lock()
		entry.inflight = false
		rt.applyScheduleOutcomeLocked(entry, occ, outcome)
		result := scheduleResultFor(entry, occ, outcome)
		rt.mu.Unlock()
		rt.sink.Scheduled(result)
	}
}

func (rt *jmRuntime) applyScheduleOutcomeLocked(entry *runningSchedule, occ *scheduledOccurrence, outcome scheduleOutcome) {
	occ.status = outcome.status
	occ.attempt = outcome.attempt
	occ.durationMS = outcome.durationMS
	occ.observedAtUnixMS = outcome.observedAtMS
	occ.sentAtUnixMS = outcome.sentAtMS
	occ.attemptErrors = cloneAttemptErrors(outcome.attemptErrors)
}

func (rt *jmRuntime) finishSchedule(entry *runningSchedule) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.deleteScheduleLocked(entry)
	if entry.cancelRequested || entry.state == "cancelled" {
		entry.state = "cancelled"
	} else {
		entry.state = "finished"
	}
	if !rt.shuttingDown {
		rt.recordTombstoneLocked(scheduleTombstoneKey(entry.key), rt.nowMilli())
	}
	rt.closeScheduleDoneLocked(entry)
}

func (rt *jmRuntime) deleteScheduleLocked(entry *runningSchedule) {
	if rt.schedules[entry.key.ScheduleRunID] == entry {
		delete(rt.schedules, entry.key.ScheduleRunID)
	}
}

func (rt *jmRuntime) closeScheduleDoneLocked(entry *runningSchedule) {
	if entry.doneClosed {
		return
	}
	entry.doneClosed = true
	close(entry.done)
}

func (rt *jmRuntime) notifyScheduleLocked(entry *runningSchedule) {
	select {
	case entry.wake <- struct{}{}:
	default:
	}
}

func nextPendingScheduleOccurrence(entry *runningSchedule) *scheduledOccurrence {
	for _, occ := range entry.occurrences {
		if !occ.skip && occ.status == "pending" {
			return occ
		}
	}
	return nil
}

func waitScheduleSignal(entry *runningSchedule, d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-entry.wake:
	}
}

func (rt *jmRuntime) cancelPendingScheduleLocked(entry *runningSchedule, now int64) []scheduleResult {
	events := make([]scheduleResult, 0)
	for _, occ := range entry.occurrences {
		if occ.skip || occ.status != "pending" {
			continue
		}
		outcome := scheduleOutcome{
			status: "cancelled", attempt: 1, observedAtMS: now,
			attemptErrors: []attemptError{},
			errorCode:     "ACTION_CANCELLED", message: "取消已生效",
		}
		rt.applyScheduleOutcomeLocked(entry, occ, outcome)
		events = append(events, scheduleResultFor(entry, occ, outcome))
	}
	return events
}

func scheduleResultFor(entry *runningSchedule, occ *scheduledOccurrence, outcome scheduleOutcome) scheduleResult {
	result := scheduleResult{
		scheduleKey:      entry.key,
		occurrenceKey:    occ.occurrenceKey,
		RunID:            entry.runID,
		CorrelationToken: entry.correlationToken,
		ActionRunID:      occ.ActionRunID,
		Attempt:          outcome.attempt,
		DurationMS:       outcome.durationMS,
		ObservedAtUnixMS: outcome.observedAtMS,
		Status:           outcome.status,
		ErrorCode:        outcome.errorCode,
		Message:          outcome.message,
		AttemptErrors:    cloneAttemptErrors(outcome.attemptErrors),
	}
	if occ.hasPlanned {
		planned := occ.plannedAtUnixMS
		result.PlannedAtUnixMS = &planned
	}
	if outcome.sentAtMS != nil {
		sent := *outcome.sentAtMS
		result.SentAtUnixMS = &sent
	}
	return result
}

func cloneAttemptErrors(items []attemptError) []attemptError {
	if len(items) > 2 {
		items = items[len(items)-2:]
	}
	out := make([]attemptError, len(items))
	copy(out, items)
	return out
}

func (rt *jmRuntime) executeScheduleOccurrence(command, botUUID string, deadline int64) scheduleOutcome {
	attempts := make([]attemptError, 0, maxScheduleOccurrenceAttempts)
	backoffs := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond}
	for attempt := int64(1); attempt <= maxScheduleOccurrenceAttempts; attempt++ {
		now := rt.nowMilli()
		if now >= deadline {
			attempts = append(attempts, attemptError{
				Attempt: attempt, ErrorCode: "COMMAND_DEADLINE_EXCEEDED",
				Message: "运行 deadline 已到", ObservedAtUnixMS: now,
			})
			return scheduleOutcome{
				status: "timed_out", attempt: attempt, durationMS: 0, observedAtMS: now,
				attemptErrors: cloneAttemptErrors(attempts),
				errorCode:     "COMMAND_DEADLINE_EXCEEDED", message: "运行 deadline 已到",
			}
		}
		b := rt.scheduleBotByUUID(botUUID)
		if b == nil {
			now = rt.nowMilli()
			attempts = append(attempts, attemptError{
				Attempt: attempt, ErrorCode: "COMMAND_RUNTIME_UNAVAILABLE",
				Message: "Bot 不存在", ObservedAtUnixMS: now,
			})
			return scheduleOutcome{
				status: "failed", attempt: attempt, durationMS: 0, observedAtMS: now,
				attemptErrors: cloneAttemptErrors(attempts),
				errorCode:     "COMMAND_RUNTIME_UNAVAILABLE", message: "Bot 不存在",
			}
		}
		started := rt.nowMilli()
		err := b.Chat(command)
		observed := rt.nowMilli()
		if err == nil {
			sent := observed
			return scheduleOutcome{
				status: "sent", attempt: attempt, durationMS: observed - started,
				observedAtMS: observed, sentAtMS: &sent,
				attemptErrors: cloneAttemptErrors(attempts),
			}
		}
		attempts = append(attempts, attemptError{
			Attempt: attempt, ErrorCode: "COMMAND_SEND_FAILED",
			Message: err.Error(), ObservedAtUnixMS: observed,
		})
		if attempt < maxScheduleOccurrenceAttempts {
			rt.sleepFor(backoffs[attempt-1])
			if rt.nowMilli() >= deadline {
				now = rt.nowMilli()
				return scheduleOutcome{
					status: "timed_out", attempt: attempt, durationMS: 0, observedAtMS: now,
					attemptErrors: cloneAttemptErrors(attempts),
					errorCode:     "COMMAND_DEADLINE_EXCEEDED", message: "运行 deadline 已到",
				}
			}
			continue
		}
		return scheduleOutcome{
			status: "failed", attempt: attempt, durationMS: observed - started,
			observedAtMS: observed, attemptErrors: cloneAttemptErrors(attempts),
			errorCode: "COMMAND_SEND_FAILED", message: err.Error(),
		}
	}
	now := rt.nowMilli()
	return scheduleOutcome{
		status: "failed", attempt: maxScheduleOccurrenceAttempts, observedAtMS: now,
		attemptErrors: cloneAttemptErrors(attempts),
		errorCode:     "COMMAND_SEND_FAILED", message: "所有重试均失败",
	}
}

func (rt *jmRuntime) scheduleBotByUUID(id string) *bot.Bot {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	instance := rt.bots[id]
	if instance == nil {
		for key, candidate := range rt.bots {
			if strings.EqualFold(key, id) {
				instance = candidate
				break
			}
		}
	}
	if instance == nil || instance.b == nil {
		return nil
	}
	return instance.b
}

func (rt *jmRuntime) pruneTombstonesLocked(now int64) {
	if len(rt.tombstones) == 0 {
		return
	}
	cutoff := now - scheduleTombstoneTTLMS
	order := make([]string, 0, len(rt.tombstoneOrder))
	for _, key := range rt.tombstoneOrder {
		created, ok := rt.tombstones[key]
		if !ok {
			continue
		}
		if created < cutoff {
			delete(rt.tombstones, key)
			continue
		}
		order = append(order, key)
	}
	rt.tombstoneOrder = order
}

func (rt *jmRuntime) recordTombstoneLocked(key string, now int64) {
	if _, exists := rt.tombstones[key]; !exists && len(rt.tombstones) >= scheduleTombstoneCapacity {
		for len(rt.tombstoneOrder) > 0 {
			oldest := rt.tombstoneOrder[0]
			rt.tombstoneOrder = rt.tombstoneOrder[1:]
			if _, ok := rt.tombstones[oldest]; ok {
				delete(rt.tombstones, oldest)
				break
			}
		}
	} else if exists && len(rt.tombstones) >= scheduleTombstoneCapacity {
		if len(rt.tombstoneOrder) > 0 {
			oldest := rt.tombstoneOrder[0]
			rt.tombstoneOrder = rt.tombstoneOrder[1:]
			delete(rt.tombstones, oldest)
		}
	}
	if _, exists := rt.tombstones[key]; !exists {
		rt.tombstoneOrder = append(rt.tombstoneOrder, key)
	}
	rt.tombstones[key] = now
}

func (rt *jmRuntime) shutdownSchedules() {
	var events []scheduleResult
	var wait []chan struct{}
	rt.mu.Lock()
	if rt.shuttingDown {
		rt.mu.Unlock()
		return
	}
	rt.shuttingDown = true
	now := rt.nowMilli()
	for _, entry := range rt.schedules {
		if entry.state == "cancelled" || entry.state == "finished" {
			continue
		}
		entry.cancelRequested = true
		entry.state = "cancelling"
		events = append(events, rt.cancelPendingScheduleLocked(entry, now)...)
		if !entry.started {
			entry.state = "cancelled"
			rt.deleteScheduleLocked(entry)
			rt.closeScheduleDoneLocked(entry)
			continue
		}
		rt.notifyScheduleLocked(entry)
		wait = append(wait, entry.done)
	}
	rt.mu.Unlock()
	for _, event := range events {
		rt.sink.Scheduled(event)
	}
	for _, done := range wait {
		<-done
	}
}
