package bot

import "testing"

func TestEntityAnglesDecodeAndTrackLook(t *testing.T) {
	tr := NewEntityTrackerForVersion(763)
	tr.handlePacket("named_entity_spawn", map[string]any{
		"entityId": int64(9), "x": 1.0, "y": 64.0, "z": 2.0,
		"yaw": int8(64), "pitch": int8(-32),
	})
	e, _ := tr.Get(9)
	if e.Yaw != 90 || e.Pitch != -45 {
		t.Fatalf("生成视角=(%v,%v)，期望 (90,-45)", e.Yaw, e.Pitch)
	}

	tr.handlePacket("rel_entity_move", map[string]any{
		"entityId": int64(9), "dX": int64(4096), "dY": int64(-2048), "dZ": int64(1024),
		"onGround": true,
	})
	e, _ = tr.Get(9)
	if e.X != 2 || e.Y != 63.5 || e.Z != 2.25 || !e.OnGround {
		t.Fatalf("rel_move 状态=%+v", e)
	}

	tr.handlePacket("entity_look", map[string]any{
		"entityId": int64(9), "yaw": int8(-64), "pitch": int8(64), "onGround": false,
	})
	e, _ = tr.Get(9)
	if e.Yaw != -90 || e.Pitch != 90 || e.OnGround {
		t.Fatalf("entity_look 状态=%+v", e)
	}

	tr.handlePacket("entity_move_look", map[string]any{
		"entityId": int64(9), "dX": int64(2048), "dY": int64(0), "dZ": int64(-4096),
		"yaw": int8(-128), "pitch": int8(32), "onGround": true,
	})
	e, _ = tr.Get(9)
	if e.X != 2.5 || e.Y != 63.5 || e.Z != 1.25 || e.Yaw != -180 || e.Pitch != 45 || !e.OnGround {
		t.Fatalf("entity_move_look 状态=%+v", e)
	}
}

func TestEntityTeleportLegacyAnglesAndGround(t *testing.T) {
	tr := NewEntityTrackerForVersion(767)
	tr.handlePacket("named_entity_spawn", map[string]any{
		"entityId": int64(11), "x": 0.0, "y": 64.0, "z": 0.0,
		"yaw": int8(0), "pitch": int8(0),
	})
	tr.handlePacket("entity_teleport", map[string]any{
		"entityId": int64(11), "x": 10.5, "y": 70.0, "z": -4.25,
		"yaw": int8(-128), "pitch": int8(64), "onGround": true,
	})
	e, _ := tr.Get(11)
	if e.X != 10.5 || e.Y != 70 || e.Z != -4.25 || e.Yaw != -180 || e.Pitch != 90 || !e.OnGround {
		t.Fatalf("旧版传送状态=%+v", e)
	}

	tr.handlePacket("spawn_entity", map[string]any{
		"entityId": int32(12), "type": int32(10),
		"x": 0.0, "y": 64.0, "z": 0.0,
		"yaw": int8(-32), "pitch": int8(16),
	})
	spawned, _ := tr.Get(12)
	if spawned.Yaw != -45 || spawned.Pitch != 22.5 {
		t.Fatalf("spawn_entity 视角=(%v,%v)", spawned.Yaw, spawned.Pitch)
	}
}
