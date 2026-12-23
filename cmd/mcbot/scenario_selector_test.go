package main

import (
	"testing"

	"github.com/wcpe/mcbot/bot"
)

func TestScenarioEntityMatchesNormalizesTypeNamespaces(t *testing.T) {
	entity := scenarioEntity{
		ID:       82,
		Kind:     "passive",
		Type:     "minecraft:sheep",
		Position: point{X: 2, Y: -60, Z: 2},
	}
	for _, selector := range []entitySelector{
		{Kind: "passive", Types: []string{"sheep"}},
		{Kind: "passive", Types: []string{"minecraft:sheep"}},
		{Kind: "passive", Types: []string{" Sheep "}},
	} {
		if !scenarioEntityMatches(entity, selector, nil, point{}, false) {
			t.Fatalf("命名空间兼容匹配失败: %+v", selector)
		}
	}
	bareEntity := entity
	bareEntity.Type = "sheep"
	if !scenarioEntityMatches(bareEntity, entitySelector{Kind: "passive", Types: []string{"minecraft:sheep"}}, nil, point{}, false) {
		t.Fatal("实体缺省命名空间时应与带命名空间的选择器匹配")
	}
	if scenarioEntityMatches(entity, entitySelector{Kind: "passive", Types: []string{"cow"}}, nil, point{}, false) {
		t.Fatal("不同实体类型不应匹配")
	}
}

func TestSnapshotOmitsCurrentStepAfterScenarioFinished(t *testing.T) {
	rt := newJMRuntime(1, &captureSink{})
	runner := &scenarioRunner{runtime: &scenarioPlan{Steps: []scenarioStep{{ID: "attack"}}}}
	inst := &jmBotInstance{
		cfg:              jmBotConfig{ID: "b1"},
		status:           "connected",
		b:                &bot.Bot{},
		runner:           runner,
		scenarioFinished: true,
	}

	snap := rt.snapshotOf(inst)
	if snap.CurrentStepID != "" {
		t.Fatalf("场景结束后不应继续上报旧步骤: %q", snap.CurrentStepID)
	}
	if snap.Behavior == "scenario_v2" {
		t.Fatalf("场景结束后不应继续标记 scenario_v2: %q", snap.Behavior)
	}

	inst.scenarioFinished = false
	snap = rt.snapshotOf(inst)
	if snap.CurrentStepID != "attack" {
		t.Fatalf("运行中应上报当前步骤: %q", snap.CurrentStepID)
	}
}
