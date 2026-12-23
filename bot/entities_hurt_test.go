package bot

import "testing"

func TestEntityTrackerHurtAnimation(t *testing.T) {
	tracker := NewEntityTrackerForVersion(763)
	tracker.handlePacket("named_entity_spawn", map[string]any{
		"entityId":   int32(42),
		"playerUUID": [16]byte{1},
		"x":          float64(1),
		"y":          float64(2),
		"z":          float64(3),
	})
	tracker.handlePacket("hurt_animation", map[string]any{"entityId": int32(42), "yaw": float32(0)})
	tracker.handlePacket("hurt_animation", map[string]any{"entityId": int32(42), "yaw": float32(90)})
	tracker.handlePacket("hurt_animation", map[string]any{"entityId": int32(99), "yaw": float32(0)})
	entity, ok := tracker.Get(42)
	if !ok {
		t.Fatal("实体 42 应被追踪")
	}
	if entity.HurtCount != 2 {
		t.Fatalf("受击动画应累计 2 次，实际 %d", entity.HurtCount)
	}
	if _, ok := tracker.Get(99); ok {
		t.Fatal("未知实体的受击动画不应凭空建实体")
	}
}
