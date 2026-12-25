package main

import "testing"

type clientEvidenceCaps struct {
	arrivalTestCaps
	snapshot []scenarioEntity
}

func (c *clientEvidenceCaps) entities() []scenarioEntity { return c.snapshot }

func TestAttackUntilUsesMobHealthAsClientEvidence(t *testing.T) {
	caps := &clientEvidenceCaps{snapshot: []scenarioEntity{{ID: 7, Health: 20, HealthKnown: true}}}
	ctx := &scenarioActionContext{Capabilities: caps, Step: scenarioStep{Stop: attackStop{EvidenceWindowMS: 1000}}}
	action := &attackUntilAction{targetEntityID: 7, hasTargetEntityID: true, clientAttackAttempts: 1, windowCounts: map[int64]int{}}
	action.observeClientEvidence(ctx, 1000)
	caps.snapshot[0].Health = 14
	action.observeClientEvidence(ctx, 1100)
	if action.damage != 6 || action.damageEvents != 1 {
		t.Fatalf("怪物生命值证据错误: damage=%v events=%d", action.damage, action.damageEvents)
	}
}

func TestAttackUntilUsesPlayerHurtAnimationAsClientEvidence(t *testing.T) {
	caps := &clientEvidenceCaps{snapshot: []scenarioEntity{{ID: 8, HurtCount: 1}}}
	ctx := &scenarioActionContext{Capabilities: caps, Step: scenarioStep{Stop: attackStop{DamageAtLeast: 1}}}
	action := &attackUntilAction{targetEntityID: 8, hasTargetEntityID: true, clientAttackAttempts: 1, windowCounts: map[int64]int{}}
	action.observeClientEvidence(ctx, 1000)
	caps.snapshot[0].HurtCount = 2
	action.observeClientEvidence(ctx, 1100)
	if action.damage != 1 || action.damageEvents != 1 {
		t.Fatalf("玩家受击动画证据错误: damage=%v events=%d", action.damage, action.damageEvents)
	}
	if !action.trustedSatisfied(ctx.Step) {
		t.Fatal("玩家受击动画应满足 damageAtLeast")
	}
}

func TestAttackUntilClientDeathCountsKill(t *testing.T) {
	caps := &clientEvidenceCaps{snapshot: []scenarioEntity{{ID: 9, Health: 4, HealthKnown: true}}}
	ctx := &scenarioActionContext{Capabilities: caps, Step: scenarioStep{Stop: attackStop{KillsAtLeast: 1}}}
	action := &attackUntilAction{targetEntityID: 9, hasTargetEntityID: true, clientAttackAttempts: 1, windowCounts: map[int64]int{}}
	action.observeClientEvidence(ctx, 1000)
	caps.snapshot[0].Dead = true
	caps.snapshot[0].Health = 0
	action.observeClientEvidence(ctx, 1100)
	if action.kills != 1 || !action.targetDead {
		t.Fatalf("死亡证据错误: kills=%d dead=%v", action.kills, action.targetDead)
	}
}
