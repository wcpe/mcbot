package main

import "testing"

func newAttackSearchContext(caps scenarioCapabilities, area *scenarioArea) *scenarioActionContext {
	radius := 24.0
	return &scenarioActionContext{
		Step: scenarioStep{
			ID: "fight", Type: "attack_until", AttackIntervalMS: 1000, Chase: true,
			Selector:   entitySelector{Kind: "hostile", Radius: &radius},
			Stop:       attackStop{DurationMS: 60000},
			SearchArea: area,
		},
		StartedAt: 1000, Deadline: 61000, Seed: 11, BotOrdinal: 2,
		CancelToken: &scenarioCancelToken{}, Capabilities: caps,
	}
}

func TestAttackUntilSearchAdvancesGoalAfterReach(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	ctx := newAttackSearchContext(caps, &scenarioArea{
		Type: "radius", Center: point{X: 0, Y: -60, Z: 0}, Radius: 24,
	})
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("搜敌启动应保持 running: %+v", result)
	}
	if len(caps.goals) != 1 {
		t.Fatalf("启动应安装首个搜敌目标: %+v", caps.goals)
	}
	first := caps.goals[0].Position
	caps.position = first
	caps.events.GoalReached++
	if result := action.tick(ctx, 1100); result.State != "running" {
		t.Fatalf("到达搜敌点后应继续搜寻: %+v", result)
	}
	if len(caps.goals) < 2 {
		t.Fatalf("到达搜敌点后应安装下一个目标: %+v", caps.goals)
	}
	if caps.goals[1].Position == first {
		t.Fatal("下一个搜敌目标不应停留在已到达的位置")
	}
}

func TestAttackUntilSearchWaypointsRotate(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	ctx := newAttackSearchContext(caps, &scenarioArea{
		Type: "waypoints",
		Waypoints: []point{
			{X: 0, Y: -60, Z: 0},
			{X: 6, Y: -60, Z: 0},
			{X: 12, Y: -60, Z: 0},
		},
	})
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("航点搜敌启动应保持 running: %+v", result)
	}
	for index := 0; index < 3; index++ {
		if len(caps.goals) <= index {
			t.Fatalf("航点搜敌应持续安装目标: %+v", caps.goals)
		}
		caps.position = caps.goals[len(caps.goals)-1].Position
		caps.events.GoalReached++
		if result := action.tick(ctx, int64(1100+index*100)); result.State != "running" {
			t.Fatalf("到达航点后应继续搜寻: %+v", result)
		}
	}
	if len(caps.goals) < 4 {
		t.Fatalf("航点搜敌应按航点轮转: %+v", caps.goals)
	}
	seen := map[point]bool{}
	for _, goal := range caps.goals[:3] {
		if seen[goal.Position] {
			t.Fatalf("航点轮转不应立即重复: %+v", caps.goals[:3])
		}
		seen[goal.Position] = true
	}
}

func TestAttackUntilSearchReplansOnPathFailure(t *testing.T) {
	caps := &arrivalTestCaps{spawned: true, position: point{X: 0, Y: -60, Z: 0}}
	ctx := newAttackSearchContext(caps, &scenarioArea{
		Type: "radius", Center: point{X: 0, Y: -60, Z: 0}, Radius: 24,
	})
	action := &attackUntilAction{}
	if result := action.start(ctx); result.State != "running" {
		t.Fatalf("搜敌启动应保持 running: %+v", result)
	}
	caps.events.PathFailed++
	if result := action.tick(ctx, 1100); result.State != "running" {
		t.Fatalf("路径失败后应继续搜寻: %+v", result)
	}
	if len(caps.goals) < 2 {
		t.Fatalf("路径失败后应重新规划搜敌目标: %+v", caps.goals)
	}
}
