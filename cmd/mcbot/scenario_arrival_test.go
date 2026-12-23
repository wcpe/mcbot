package main

import "testing"

type arrivalTestCaps struct {
	spawned  bool
	position point
	events   scenarioPathfinderEvents
	goals    []scenarioPathfinderGoal
	clears   int
}

func (c *arrivalTestCaps) now() int64                  { return 0 }
func (c *arrivalTestCaps) isSpawned() bool             { return c.spawned }
func (c *arrivalTestCaps) connectionEndReason() string { return "" }
func (c *arrivalTestCaps) getPosition() (point, bool)  { return c.position, c.spawned }
func (c *arrivalTestCaps) setPathfinderGoal(goal scenarioPathfinderGoal) scenarioPathfinderResult {
	c.goals = append(c.goals, goal)
	return scenarioPathfinderResult{Status: "set"}
}
func (c *arrivalTestCaps) clearPathfinderGoal()                       { c.clears++ }
func (c *arrivalTestCaps) pathfinderEvents() scenarioPathfinderEvents { return c.events }
func (c *arrivalTestCaps) entities() []scenarioEntity                 { return nil }
func (c *arrivalTestCaps) attack(int32) bool                          { return false }
func (c *arrivalTestCaps) isDead() bool                               { return false }
func (c *arrivalTestCaps) respawn()                                   {}
func (c *arrivalTestCaps) spawnEventSeq() int64                       { return 0 }
func (c *arrivalTestCaps) chat(string) error                          { return nil }

func TestScenarioGoalReachedToleratesStopBoundary(t *testing.T) {
	goal := point{X: 4, Y: -60, Z: -7}
	if !scenarioGoalReached(point{X: 5 + 1e-12, Y: -60, Z: -7}, goal, 1) {
		t.Fatal("停在目标半径上的浮点边界应判定到达")
	}
	if !scenarioGoalReached(point{X: 5, Y: -59.98, Z: -7}, goal, 1) {
		t.Fatal("微小高度差不应阻止到达判定")
	}
	if scenarioGoalReached(point{X: 5.2, Y: -60, Z: -7}, goal, 1) {
		t.Fatal("超出容差不应判定到达")
	}
	if scenarioGoalReached(point{X: 4, Y: -58, Z: -7}, goal, 1) {
		t.Fatal("明显高度差不应判定到达")
	}
}

func TestRoamArrivesAtBoundaryAndPauses(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	step := scenarioStep{
		ID: "roam", Type: "roam_in_area", DurationMS: 60000, TimeoutMS: 60000,
		Area:    scenarioArea{Type: "radius", Center: point{X: 0, Y: -60, Z: 0}, Radius: 12},
		PauseMS: scenarioPauseRange{Min: 0, Max: 0}, MaxPathFailures: 5,
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 61000, Seed: 20261223, BotOrdinal: 1,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &roamInAreaAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("roam 启动应 running: %+v", result)
	}
	if len(caps.goals) != 1 {
		t.Fatalf("roam 启动应安装目标: %+v", caps.goals)
	}
	goal := caps.goals[0].Position
	caps.position = point{X: goal.X + caps.goals[0].Radius + 1e-12, Y: goal.Y, Z: goal.Z}
	beforeClears := caps.clears
	if result := action.tick(ctx, 2000); result.State != "running" {
		t.Fatalf("roam 到达边界应继续运行: %+v", result)
	}
	if !action.hasPause {
		t.Fatal("到达目标半径后应进入暂停")
	}
	if caps.clears <= beforeClears {
		t.Fatal("进入暂停应清理路径目标")
	}
	if result := action.tick(ctx, 2001); result.State != "running" {
		t.Fatalf("暂停结束后应继续漫游: %+v", result)
	}
	if len(caps.goals) < 2 {
		t.Fatal("暂停结束后应安装下一个目标")
	}
}

func TestRoamReplansNewGoalOnPathFailure(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	step := scenarioStep{
		ID: "roam", Type: "roam_in_area", DurationMS: 60000, TimeoutMS: 60000,
		Area:            scenarioArea{Type: "radius", Center: point{X: 0, Y: -60, Z: 0}, Radius: 12},
		MaxPathFailures: 5,
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 61000, Seed: 7, BotOrdinal: 3,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &roamInAreaAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("roam 启动应 running: %+v", result)
	}
	first := caps.goals[0].Position
	caps.events.PathFailed++
	action.tick(ctx, 2000)
	if len(caps.goals) < 2 {
		t.Fatal("路径失败后应重新规划目标")
	}
	if caps.goals[1].Position == first {
		t.Fatal("路径失败后的重置应选择新目标而不是原目标")
	}
	var final scenarioActionResult
	for i := 0; i < 4; i++ {
		caps.events.PathFailed++
		final = action.tick(ctx, int64(3000+i*1000))
	}
	if action.failures != 5 {
		t.Fatalf("失败次数应为 5: %d", action.failures)
	}
	if final.State != "failed" || final.ErrorCode != "PATH_NOT_FOUND" {
		t.Fatalf("达到失败上限应 PATH_NOT_FOUND: %+v", final)
	}
}

func TestMoveToAndWaitBoundaryArrival(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	step := scenarioStep{
		ID: "walk", Type: "move_to_and_wait", TimeoutMS: 20000,
		Pos: &point{X: 4, Y: -60, Z: 4}, Radius: 1.5,
	}
	ctx := &scenarioActionContext{
		Step: step, StartedAt: 1000, Deadline: 21000, Seed: 1, BotOrdinal: 1,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
	action := &moveToAndWaitAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("move_to_and_wait 启动应 running: %+v", result)
	}
	caps.position = point{X: 4 + 1.5 + 1e-12, Y: -60, Z: 4}
	if result := action.tick(ctx, 2000); result.State != "running" {
		t.Fatalf("到达边界需等待稳定窗口: %+v", result)
	}
	if result := action.tick(ctx, 2500); result.State != "succeeded" {
		t.Fatalf("稳定窗口后应成功: %+v", result)
	}
}
