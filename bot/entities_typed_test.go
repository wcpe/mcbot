package bot

// 类型化快道语义对拍：handleTyped 与 handlePacket（解释器路径）
// 对同一逻辑输入产生相同实体表状态——快道迁移的正确性锁定。

import (
	"testing"

	"github.com/wcpe/mcproto/genproto/p763"
)

func TestTypedTrackerParity(t *testing.T) {
	// 两表同初始状态：实体 42 在 (100, 64, -200)
	seed := func() *EntityTracker {
		tr := NewEntityTrackerForVersion(763)
		tr.handlePacket("named_entity_spawn", map[string]any{
			"entityId": int64(42), "x": 100.0, "y": 64.0, "z": -200.0, "yaw": int64(0), "pitch": int64(0),
		})
		return tr
	}
	typed, interp := seed(), seed()

	// 类型化路径：rel_entity_move dx=4096 dy=-2048 dz=1024 → (+1, -0.5, +0.25)
	typed.handleTyped("rel_entity_move", &p763.S2CRelEntityMove{
		EntityId: 42, DX: 4096, DY: -2048, DZ: 1024, OnGround: true,
	})
	// 解释器路径同逻辑输入
	interp.handlePacket("rel_entity_move", map[string]any{
		"entityId": int64(42), "dX": int64(4096), "dY": int64(-2048), "dZ": int64(1024),
	})

	te, _ := typed.Get(42)
	ie, _ := interp.Get(42)
	if te.X != ie.X || te.Y != ie.Y || te.Z != ie.Z {
		t.Errorf("rel_move 状态分叉: typed=(%v,%v,%v) interp=(%v,%v,%v)", te.X, te.Y, te.Z, ie.X, ie.Y, ie.Z)
	}
	if te.X != 101.0 || te.Y != 63.5 || te.Z != -199.75 {
		t.Errorf("typed 位移量错误: (%v,%v,%v) 期望 (101,63.5,-199.75)", te.X, te.Y, te.Z)
	}

	// entity_teleport 对拍
	typed.handleTyped("entity_teleport", &p763.S2CEntityTeleport{
		EntityId: 42, X: 50.5, Y: 70.0, Z: 60.25,
	})
	interp.handlePacket("entity_teleport", map[string]any{
		"entityId": int64(42), "x": 50.5, "y": 70.0, "z": 60.25,
	})
	te, _ = typed.Get(42)
	ie, _ = interp.Get(42)
	if te.X != ie.X || te.Y != ie.Y || te.Z != ie.Z {
		t.Errorf("teleport 状态分叉: typed=(%v,%v,%v) interp=(%v,%v,%v)", te.X, te.Y, te.Z, ie.X, ie.Y, ie.Z)
	}

	// 形态不符回退信号：非族类型必须 false
	if typed.handleTyped("rel_entity_move", &p763.S2CKeepAlive{}) {
		t.Errorf("非族类型误消费——回退机制失效")
	}
}

func TestEntityTrackerResetClearsPhantomEntries(t *testing.T) {
	tr := NewEntityTrackerForVersion(763)
	tr.handlePacket("spawn_entity", map[string]any{"entityId": int32(42), "type": int64(100), "x": 1.0, "y": 2.0, "z": 3.0})
	if tr.Count() != 1 {
		t.Fatalf("spawn 后表长=%d 期望 1", tr.Count())
	}
	tr.Reset()
	if tr.Count() != 0 {
		t.Fatalf("Reset 后表长=%d 期望 0", tr.Count())
	}
	if _, _, ok := tr.Nearest(1, 2, 3, -1); ok {
		t.Fatal("Reset 后不应命中任何实体")
	}
}
