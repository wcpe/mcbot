package main

import "testing"

func TestCommandScheduleApplyIdempotentForIdenticalBarrierRequest(t *testing.T) {
	sink := &captureSink{}
	rt := newJMRuntime(1, sink)
	rt.nowFn = func() int64 { return 1_000_000 }
	request := scheduleRequest{
		scheduleKey: scheduleKey{
			RunUUID:       "11111111-1111-4111-8111-111111111111",
			BotUUID:       "22222222-2222-4222-8222-222222222222",
			Generation:    1,
			StepID:        "command-schedule",
			ScheduleRunID: "33333333-3333-4333-8333-333333333333",
		},
		RunID:             "7",
		CorrelationToken:  "44444444-4444-4444-8444-444444444444",
		StartMode:         "barrier",
		BarrierKey:        "ready",
		RunDeadlineUnixMS: 1_060_000,
		JitterSeed:        "0",
	}
	request.Plan.DurationMS = 5_000
	request.Plan.Occurrences = []occurrence{{
		occurrenceKey: occurrenceKey{CommandID: "say-ready", Occurrence: 0},
		ActionRunID:   "55555555-5555-4555-8555-555555555555",
		Command:       "/say ready",
	}}

	rt.mu.Lock()
	first, _, startsFirst := rt.dispatchScheduleLocked("command-schedule", request)
	second, _, startsSecond := rt.dispatchScheduleLocked("command-schedule", request)
	conflict := request
	conflict.CorrelationToken = "66666666-6666-4666-8666-666666666666"
	rejected, _, startsRejected := rt.dispatchScheduleLocked("command-schedule", conflict)
	rt.mu.Unlock()

	if !first.Accepted || !second.Accepted {
		t.Fatalf("相同 barrier Apply 必须幂等 accepted: first=%+v second=%+v", first, second)
	}
	if len(startsFirst) != 0 || len(startsSecond) != 0 || len(startsRejected) != 0 {
		t.Fatalf("prepared barrier 不应提前启动: %d %d %d", len(startsFirst), len(startsSecond), len(startsRejected))
	}
	if rejected.Accepted || rejected.ErrorCode != "COMMAND_SCHEDULE_REJECTED" {
		t.Fatalf("冲突 Apply 必须拒绝: %+v", rejected)
	}
}

func TestCommandScheduleReleaseAllowsPastReleaseAtBeforeDeadline(t *testing.T) {
	sink := &captureSink{}
	rt := newJMRuntime(1, sink)
	rt.nowFn = func() int64 { return 1_000_000 }
	request := scheduleRequest{
		scheduleKey: scheduleKey{
			RunUUID:       "11111111-1111-4111-8111-111111111111",
			BotUUID:       "22222222-2222-4222-8222-222222222222",
			Generation:    1,
			StepID:        "command-schedule",
			ScheduleRunID: "33333333-3333-4333-8333-333333333333",
		},
		RunID:             "7",
		CorrelationToken:  "44444444-4444-4444-8444-444444444444",
		StartMode:         "barrier",
		BarrierKey:        "ready",
		RunDeadlineUnixMS: 1_060_000,
		JitterSeed:        "0",
	}
	request.Plan.DurationMS = 5_000
	request.Plan.Occurrences = []occurrence{{
		occurrenceKey: occurrenceKey{CommandID: "say-ready", Occurrence: 0},
		ActionRunID:   "55555555-5555-4555-8555-555555555555",
		Command:       "/say ready",
	}}

	rt.mu.Lock()
	prepared, _, _ := rt.dispatchScheduleLocked("command-schedule", request)
	released, events, starts := rt.dispatchScheduleLocked("command-schedule-release", scheduleRequest{
		scheduleKey:     request.scheduleKey,
		BarrierKey:      "ready",
		ReleaseAtUnixMS: 999_000,
	})
	if released.Accepted && len(starts) > 0 {
		rt.mu.Unlock()
	} else {
		rt.mu.Unlock()
		t.Fatalf("截止前过期 releaseAt 应允许恢复释放: prepared=%+v released=%+v", prepared, released)
	}
	_ = events
	rt.mu.Lock()
	rt.deleteScheduleLocked(starts[0])
	rt.closeScheduleDoneLocked(starts[0])
	rt.mu.Unlock()
}
