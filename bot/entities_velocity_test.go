package bot

import (
	"math"
	"testing"
)

func seedVelocityEntity(t *testing.T, protocol int32, velocity map[string]any) *EntityTracker {
	t.Helper()
	tr := NewEntityTrackerForVersion(protocol)
	tr.handlePacket("spawn_entity", map[string]any{
		"entityId": int32(7), "type": int32(10),
		"x": 10.0, "y": 64.0, "z": -3.0,
		"yaw": float32(0), "pitch": float32(0),
		"velocity": velocity,
	})
	return tr
}

func assertEntityPose(t *testing.T, tr *EntityTracker, wantX, wantY, wantZ, wantDX, wantDY, wantDZ float64) {
	t.Helper()
	e, ok := tr.Get(7)
	if !ok {
		t.Fatal("实体 7 未注册")
	}
	for _, c := range []struct {
		name string
		got  float64
		want float64
	}{
		{"x", e.X, wantX}, {"y", e.Y, wantY}, {"z", e.Z, wantZ},
		{"dx", e.DX, wantDX}, {"dy", e.DY, wantDY}, {"dz", e.DZ, wantDZ},
	} {
		if math.Abs(c.got-c.want) > 1e-6 {
			t.Errorf("%s=%v，期望 %v", c.name, c.got, c.want)
		}
	}
}

func TestEntityTeleportRelativeVelocityAndPosition(t *testing.T) {
	tr := seedVelocityEntity(t, 768, map[string]any{
		"x": int16(8000), "y": int16(-16000), "z": int16(4000),
	})
	// flags: x|y|z|dx|dy|dz = 1+2+4+32+64+128。
	tr.handlePacket("entity_teleport", map[string]any{
		"entityId": int32(7),
		"x":        0.5, "y": 1.0, "z": -0.25,
		"dx": 0.25, "dy": -0.5, "dz": 1.0,
		"yaw": float32(30), "pitch": float32(15), "flags": uint32(231),
	})
	assertEntityPose(t, tr, 10.5, 65.0, -3.25, 1.25, -2.5, 1.5)
	e, _ := tr.Get(7)
	if e.Yaw != 30 || e.Pitch != 15 {
		t.Errorf("视角=(%v,%v)，期望 (30,15)", e.Yaw, e.Pitch)
	}
}

func TestEntityTeleportRotatesRelativeVelocity(t *testing.T) {
	tr := seedVelocityEntity(t, 768, map[string]any{
		"x": int16(8000), "y": int16(16000), "z": int16(24000),
	})
	// 256=ROTATE_DELTA，32|64|128=速度三分量相对。
	tr.handlePacket("entity_teleport", map[string]any{
		"entityId": int32(7),
		"x":        10.0, "y": 64.0, "z": -3.0,
		"dx": 0.25, "dy": -0.5, "dz": 0.75,
		"yaw": float32(41.25), "pitch": float32(-27.5), "flags": uint32(480),
	})
	e, _ := tr.Get(7)
	if math.Abs(e.DX-(-0.39384152682629290+0.25)) > 2e-6 ||
		math.Abs(e.DY-(3.1592304110527040-0.5)) > 2e-6 ||
		math.Abs(e.DZ-(1.9656473304249290+0.75)) > 2e-6 {
		t.Errorf("旋转速度=(%.9f,%.9f,%.9f)", e.DX, e.DY, e.DZ)
	}
}

func TestSyncEntityPositionUsesAbsoluteVelocity(t *testing.T) {
	tr := seedVelocityEntity(t, 773, map[string]any{
		"x": 5.0, "y": -6.0, "z": 7.0,
	})
	tr.handlePacket("sync_entity_position", map[string]any{
		"entityId": int32(7),
		"x":        1.0, "y": 2.0, "z": 3.0,
		"dx": 0.5, "dy": -0.25, "dz": 0.75,
		"yaw": float32(90), "pitch": float32(45),
	})
	assertEntityPose(t, tr, 1, 2, 3, 0.5, -0.25, 0.75)
	e, _ := tr.Get(7)
	if e.Yaw != 90 || e.Pitch != 45 {
		t.Errorf("视角=(%v,%v)，期望 (90,45)", e.Yaw, e.Pitch)
	}
}

func TestEntityVelocityPacketFeedsRelativeTeleport(t *testing.T) {
	tr := seedVelocityEntity(t, 773, map[string]any{
		"x": 0.5, "y": 0.0, "z": 0.0,
	})
	tr.handlePacket("entity_velocity", map[string]any{
		"entityId": int32(7),
		"velocity": map[string]any{"x": 1.5, "y": -2.0, "z": 0.25},
	})
	// 仅 dx 位相对：dy/dz 使用包内绝对速度。
	tr.handlePacket("entity_teleport", map[string]any{
		"entityId": int32(7),
		"x":        10.0, "y": 64.0, "z": -3.0,
		"dx": 0.5, "dy": 9.0, "dz": 8.0,
		"yaw": float32(0), "pitch": float32(0), "flags": uint32(32),
	})
	assertEntityPose(t, tr, 10, 64, -3, 2.0, 9.0, 8.0)
}
