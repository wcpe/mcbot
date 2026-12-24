package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/wcpe/mcbot/bot"
)

type detailRecord struct {
	botID, code, msg string
}

type botEventRecord struct {
	botID, typ string
	data       map[string]any
}

type captureSink struct {
	mu        sync.Mutex
	details   []detailRecord
	botEvents []botEventRecord
	states    [][]*jmSnapshot
	actions   []actionEvent
	progress  []scriptProgress
}

func (s *captureSink) WorkerReady(*jmRuntime)                {}
func (s *captureSink) Heartbeat(int64, int64, uint64, int64) {}
func (s *captureSink) Action(e actionEvent) {
	s.mu.Lock()
	s.actions = append(s.actions, e)
	s.mu.Unlock()
}
func (s *captureSink) Progress(e scriptProgress) {
	s.mu.Lock()
	s.progress = append(s.progress, e)
	s.mu.Unlock()
}
func (s *captureSink) Scheduled(scheduleResult) {}
func (s *captureSink) BotState(snaps []*jmSnapshot) {
	s.mu.Lock()
	s.states = append(s.states, snaps)
	s.mu.Unlock()
}
func (s *captureSink) BotError(msg string)                    { s.record("", "", msg) }
func (s *captureSink) BotErrorDetail(botID, code, msg string) { s.record(botID, code, msg) }
func (s *captureSink) BotEvent(botID, typ string, data map[string]any) {
	s.mu.Lock()
	s.botEvents = append(s.botEvents, botEventRecord{botID, typ, data})
	s.mu.Unlock()
}
func (s *captureSink) emit(any) {}
func (s *captureSink) record(botID, code, msg string) {
	s.mu.Lock()
	s.details = append(s.details, detailRecord{botID, code, msg})
	s.mu.Unlock()
}
func (s *captureSink) detailSnapshot() []detailRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]detailRecord(nil), s.details...)
}
func (s *captureSink) eventSnapshot() []botEventRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]botEventRecord(nil), s.botEvents...)
}

type stubScenarioCaps struct {
	spawned bool
	reason  string
	opName  string
	opArgs  json.RawMessage
	opOut   any
	opErr   error
}

func (c *stubScenarioCaps) now() int64                  { return 1000 }
func (c *stubScenarioCaps) isSpawned() bool             { return c.spawned }
func (c *stubScenarioCaps) connectionEndReason() string { return c.reason }
func (c *stubScenarioCaps) getPosition() (point, bool)  { return point{}, false }
func (c *stubScenarioCaps) setPathfinderGoal(scenarioPathfinderGoal) scenarioPathfinderResult {
	return scenarioPathfinderResult{}
}
func (c *stubScenarioCaps) clearPathfinderGoal() {}
func (c *stubScenarioCaps) pathfinderEvents() scenarioPathfinderEvents {
	return scenarioPathfinderEvents{}
}
func (c *stubScenarioCaps) entities() []scenarioEntity           { return nil }
func (c *stubScenarioCaps) attack(int32) bool                    { return false }
func (c *stubScenarioCaps) isDead() bool                         { return false }
func (c *stubScenarioCaps) respawn()                             {}
func (c *stubScenarioCaps) spawnEventSeq() int64                 { return 0 }
func (c *stubScenarioCaps) chat(string) error                    { return nil }
func (c *stubScenarioCaps) setConnectionEndReason(reason string) { c.reason = reason }
func (c *stubScenarioCaps) vanillaOp(name string, args json.RawMessage) (any, error) {
	c.opName, c.opArgs = name, args
	return c.opOut, c.opErr
}

func TestWaitSpawnConnectionEnded(t *testing.T) {
	scenario := &scenarioPlan{Key: "cohort", Steps: []scenarioStep{{
		ID: "wait", Type: "wait_spawn", MaxAttempts: 1, TimeoutMS: 30000,
	}}}
	caps := &stubScenarioCaps{}
	var events []actionEvent
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID: "b1", RunID: "run1", Generation: 1, CohortKey: "cohort",
		Scenario: scenario, Capabilities: caps,
		EmitActionEvent: func(e actionEvent) { events = append(events, e) },
		NextActionRunID: func() string { return "a1" },
	})
	if err != nil {
		t.Fatalf("runner 创建失败: %v", err)
	}
	if err := runner.start(1000); err != nil {
		t.Fatalf("runner 启动失败: %v", err)
	}
	if runner.isTerminal() {
		t.Fatalf("wait_spawn 未 spawn 时不应终态")
	}
	runner.connectionEnded("EOF", 1001)
	if !runner.isTerminal() || runner.terminalOutcome() != "failed" {
		t.Fatalf("断线应判 failed: terminal=%v outcome=%q", runner.isTerminal(), runner.terminalOutcome())
	}
	if len(events) == 0 {
		t.Fatalf("断线未产生动作事件")
	}
	last := events[len(events)-1]
	if last.ErrorCode != "CONNECT_ENDED" || last.Status != "failed" || !strings.Contains(last.Message, "EOF") {
		t.Fatalf("断线终态应为 CONNECT_ENDED 且带原因: %+v", last)
	}
}

func TestNonWaitSpawnConnectionEndedCancels(t *testing.T) {
	scenario := &scenarioPlan{Key: "cohort", Steps: []scenarioStep{{
		ID: "wait", Type: "wait", DurationMS: 30000, MaxAttempts: 1, TimeoutMS: 30000,
	}}}
	var events []actionEvent
	runner, err := newScenarioRunner(scenarioRunnerOptions{
		BotID: "b1", RunID: "run1", Generation: 1, CohortKey: "cohort",
		Scenario: scenario, Capabilities: &stubScenarioCaps{},
		EmitActionEvent: func(e actionEvent) { events = append(events, e) },
		NextActionRunID: func() string { return "a1" },
	})
	if err != nil {
		t.Fatalf("runner 创建失败: %v", err)
	}
	if err := runner.start(1000); err != nil {
		t.Fatalf("runner 启动失败: %v", err)
	}
	runner.connectionEnded("EOF", 1001)
	if !runner.isTerminal() || runner.terminalOutcome() != "cancelled" {
		t.Fatalf("非 wait_spawn 断线应取消: terminal=%v outcome=%q", runner.isTerminal(), runner.terminalOutcome())
	}
	last := events[len(events)-1]
	if last.ErrorCode != "ACTION_CANCELLED" {
		t.Fatalf("取消事件错误码不符: %+v", last)
	}
}

func TestTypedBotErrorsEmitSingleDetailEvent(t *testing.T) {
	sink := &captureSink{}
	rt := newJMRuntime(1, sink)

	err := rt.setBehavior("missing", "wander", "", nil)
	var be *botError
	if !errors.As(err, &be) || be.BotID != "missing" || be.ErrorCode != "" || !strings.Contains(be.Message, "不存在") {
		t.Fatalf("缺失 Bot 错误未类型化: %v", err)
	}
	rt.emitBotErrorFor(err, "missing")
	if got := sink.detailSnapshot(); len(got) != 1 || got[0].botID != "missing" || got[0].code != "" {
		t.Fatalf("错误事件未携带 botId: %+v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inst := &jmBotInstance{
		cfg: jmBotConfig{ID: "fleet1"}, ctx: ctx, status: "connected",
		b: &bot.Bot{}, scenario: &scenarioPlan{Key: "k"}, done: make(chan struct{}),
	}
	rt.mu.Lock()
	rt.bots["fleet1"] = inst
	rt.mu.Unlock()

	err = rt.setBehavior("fleet1", "wander", "", nil)
	if !errors.As(err, &be) || be.BotID != "fleet1" || be.ErrorCode != "fleet_managed" {
		t.Fatalf("Fleet 场景行为切换未类型化拒绝: %v", err)
	}
	rt.emitBotErrorFor(err, "fleet1")

	err = rt.runScript("s1", []string{"fleet1"}, []operation{{Action: "chat", Message: "hi"}})
	if !errors.As(err, &be) || be.BotID != "fleet1" || be.ErrorCode != "fleet_managed" {
		t.Fatalf("Fleet 场景 run-script 未类型化拒绝: %v", err)
	}
	if got := sink.detailSnapshot(); len(got) != 2 {
		t.Fatalf("runScript 内部不应重复发事件: %+v", got)
	}
	rt.emitBotErrorFor(err, "")
	got := sink.detailSnapshot()
	if len(got) != 3 || got[2].botID != "fleet1" || got[2].code != "fleet_managed" {
		t.Fatalf("runScript 拒绝事件缺少 botId/errorCode: %+v", got)
	}
}

func TestJSONSetBehaviorSuccessEmitsTarget(t *testing.T) {
	sink := &captureSink{}
	rt := newJMRuntime(1, sink)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inst := &jmBotInstance{
		cfg: jmBotConfig{ID: "b1"}, ctx: ctx, status: "connected",
		b: &bot.Bot{}, plan: behaviorPlan{name: "idle"}, done: make(chan struct{}),
	}
	rt.mu.Lock()
	rt.bots["b1"] = inst
	rt.mu.Unlock()
	raw := json.RawMessage(`{"botId":"b1","behavior":"follow","target":"Steve"}`)
	if err := rt.handleJSON(sink, "set-behavior", raw); err != nil {
		t.Fatalf("set-behavior 处理失败: %v", err)
	}
	events := sink.eventSnapshot()
	if len(events) != 1 || events[0].botID != "b1" || events[0].typ != "behavior-changed" {
		t.Fatalf("behavior-changed 事件缺失: %+v", events)
	}
	if events[0].data["behavior"] != "follow" || events[0].data["target"] != "Steve" {
		t.Fatalf("behavior-changed 数据不完整: %+v", events[0].data)
	}
}
