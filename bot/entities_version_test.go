package bot

import "testing"

// TestSpawnEntityPlayerClassification 1.20.2+ spawn_entity 玩家判别：
// 类型 id 命中版本注册表玩家 id 即 IsPlayer——774（1.21.11）玩家 id 155。
func TestSpawnEntityPlayerClassification(t *testing.T) {
	tr := NewEntityTrackerForVersion(774)
	vals := map[string]any{
		"entityId": int32(42), "type": int32(155),
		"x": 1.0, "y": 64.0, "z": 2.0, "yaw": 0.0, "pitch": 0.0,
	}
	tr.handlePacket("spawn_entity", vals)
	e, ok := tr.Get(42)
	if !ok {
		t.Fatal("实体未注册")
	}
	if !e.IsPlayer {
		t.Error("type=155 在 774 应判为玩家")
	}
	// 非玩家类型不误判
	vals["entityId"] = int32(43)
	vals["type"] = int32(10)
	tr.handlePacket("spawn_entity", vals)
	e2, _ := tr.Get(43)
	if e2.IsPlayer {
		t.Error("type=10 不应判为玩家")
	}
	// 版本未知（0）保守不误判
	tr0 := NewEntityTracker()
	vals["entityId"] = int32(44)
	vals["type"] = int32(155)
	tr0.handlePacket("spawn_entity", vals)
	e3, _ := tr0.Get(44)
	if e3.IsPlayer {
		t.Error("版本未知时不应判玩家")
	}
}
