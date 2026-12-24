package main

import "testing"

type respawnTestCaps struct {
	dead          bool
	seq           int64
	respawns      int
	ignoreRespawn bool
}

func (c *respawnTestCaps) now() int64                                            { return 0 }
func (c *respawnTestCaps) isSpawned() bool                                        { return !c.dead }
func (c *respawnTestCaps) connectionEndReason() string                            { return "" }
func (c *respawnTestCaps) getPosition() (point, bool)                             { return point{}, true }
func (c *respawnTestCaps) setPathfinderGoal(scenarioPathfinderGoal) scenarioPathfinderResult {
	return scenarioPathfinderResult{}
}
func (c *respawnTestCaps) clearPathfinderGoal()                       {}
func (c *respawnTestCaps) pathfinderEvents() scenarioPathfinderEvents { return scenarioPathfinderEvents{} }
func (c *respawnTestCaps) entities() []scenarioEntity                 { return nil }
func (c *respawnTestCaps) attack(int32) bool                          { return false }
func (c *respawnTestCaps) isDead() bool                               { return c.dead }
func (c *respawnTestCaps) respawn() {
	c.respawns++
	if c.ignoreRespawn {
		return
	}
	c.dead = false
	c.seq++
}
func (c *respawnTestCaps) spawnEventSeq() int64 { return c.seq }
func (c *respawnTestCaps) chat(string) error    { return nil }

func newRespawnTestContext(caps *respawnTestCaps) *scenarioActionContext {
	return &scenarioActionContext{
		Step: scenarioStep{
			ID: "rejoin", Type: "respawn_and_rejoin",
			EntryStepID: "spawn", TimeoutMS: 30000,
		},
		StartedAt: 1000, Deadline: 31000,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
}

// TestRespawnAndRejoinRespawnsWhenDeathArrivesWhileWaiting 等待期间死亡
// 必须主动请求重生（服务端只在收到 client_command 后重生）。
func TestRespawnAndRejoinRespawnsWhenDeathArrivesWhileWaiting(t *testing.T) {
	caps := &respawnTestCaps{ignoreRespawn: true}
	ctx := newRespawnTestContext(caps)
	action := &respawnAndRejoinAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("存活启动应 running: %+v", result)
	}
	if caps.respawns != 0 {
		t.Fatalf("存活时不应请求重生: %d", caps.respawns)
	}

	caps.dead = true
	if result := action.tick(ctx, 2000); result.State != "running" {
		t.Fatalf("死亡等待中应 running: %+v", result)
	}
	if caps.respawns != 1 {
		t.Fatalf("等待中死亡应立即请求重生: %d", caps.respawns)
	}

	// 服务端响应重生：spawn 事件推进。
	caps.ignoreRespawn = false
	caps.dead = false
	caps.seq++
	result := action.tick(ctx, 2100)
	if result.State != "succeeded" || result.JumpToStepID != "spawn" {
		t.Fatalf("重生事件到达后应成功并跳回入口: %+v", result)
	}
}

// TestRespawnAndRejoinRetriesLostRespawn 重生请求无果时按间隔重发，
// 避免丢包后永久等待到步骤超时。
func TestRespawnAndRejoinRetriesLostRespawn(t *testing.T) {
	caps := &respawnTestCaps{dead: true, ignoreRespawn: true}
	ctx := newRespawnTestContext(caps)
	action := &respawnAndRejoinAction{}
	action.start(ctx)
	if caps.respawns != 1 {
		t.Fatalf("起始死亡应请求重生: %d", caps.respawns)
	}
	action.tick(ctx, 2500)
	if caps.respawns != 1 {
		t.Fatalf("间隔未到不应重发: %d", caps.respawns)
	}
	action.tick(ctx, 3000)
	if caps.respawns != 2 {
		t.Fatalf("间隔已到应重发: %d", caps.respawns)
	}
	action.tick(ctx, 3500)
	if caps.respawns != 2 {
		t.Fatalf("间隔未到不应重发: %d", caps.respawns)
	}
	action.tick(ctx, 5000)
	if caps.respawns != 3 {
		t.Fatalf("再次到期应重发: %d", caps.respawns)
	}
}
