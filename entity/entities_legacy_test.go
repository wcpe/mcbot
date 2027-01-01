package entity

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// 字节按原版元数据结构手工构造，特别覆盖 1.7–1.8 的无符号位段键。
func TestHealthFieldEveryProtocol(t *testing.T) {
	registry := version.NewRegistry()
	for _, p := range data.Versions {
		reg, err := registry.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		body := []byte{9}
		if p <= 5 {
			body = []byte{0, 0, 0, 9}
		}
		end := byte(255)
		switch {
		case p <= 47:
			body = append(body, 3<<5|6)
			end = 127
		case p <= 110:
			body = append(body, 6, 2)
		case p <= 404:
			body = append(body, 7, 2)
		case p <= 754:
			body = append(body, 8, 2)
		case p <= 760:
			body = append(body, 9, 2)
		default:
			body = append(body, 9, 3)
		}
		body = append(binary.BigEndian.AppendUint32(body, math.Float32bits(8)), end)
		v := session.NewVersionedConn(nil, reg, p)
		m, ok, err := v.DecodeClientbound("entity_metadata", body)
		if err != nil || !ok {
			t.Fatalf("%d 生命值解码 %v", p, err)
		}
		tr := NewTracker()
		tr.BindProtocol(p)
		tr.HandlePacket("named_entity_spawn", map[string]any{"entityId": int32(9), "x": 1, "y": 2, "z": 3})
		tr.HandlePacket("entity_metadata", m)
		if e, found := tr.Get(9); !found || !e.HealthKnown || e.Health != 8 {
			t.Errorf("%d 生命值 %+v", p, e)
		}
	}
}

func TestEarlySpawnSpaceAndMovement(t *testing.T) {
	tr := NewTrackerForVersion(4)
	tr.HandlePacket("spawn_entity_living", map[string]any{"entityId": int32(3), "type": uint8(50), "x": int32(-16), "y": int32(64), "z": int32(32), "velocityX": int16(4000)})
	tr.HandlePacket("spawn_entity", map[string]any{"entityId": int32(4), "type": int8(50), "x": int32(-16), "y": int32(64), "z": int32(32)})
	tr.HandlePacket("rel_entity_move", map[string]any{"entityId": int32(3), "dX": int8(32), "dY": int8(-8)})
	e, _ := tr.Get(3)
	o, _ := tr.Get(4)
	if e.TypeName != "creeper" || !e.Hostile() || e.X != .5 || e.Y != 1.75 || e.Z != 1 || e.DX != .5 || o.TypeName != "tnt" || o.Attackable(0) {
		t.Fatalf("实体编号、坐标或速度错误 %+v %+v", e, o)
	}
	tr.HandlePacket("entity_teleport", map[string]any{"entityId": int32(3), "x": int32(-32), "y": int32(128), "z": int32(0)})
	if e, _ = tr.Get(3); e.X != -1 || e.Y != 4 {
		t.Fatalf("旧版传送坐标 %+v", e)
	}
	tr.BindProtocol(755)
	if tr.Count() != 0 {
		t.Fatal("切换协议后残留实体")
	}
	tr.HandlePacket("named_entity_spawn", map[string]any{"entityId": int32(1)})
	if !IsEntityPacket("destroy_entity") || !tr.HandlePacket("destroy_entity", map[string]any{"entityId": int32(1)}) || tr.Count() != 0 {
		t.Fatal("1.17 单实体移除失败")
	}
}

func TestSteppedEntityMovement(t *testing.T) {
	for _, p := range []int32{777, 778, 779} {
		tr := NewTrackerForVersion(p)
		tr.HandlePacket("spawn_entity", map[string]any{"entityId": int32(7), "type": int32(30), "x": 1, "y": 2, "z": 3})
		tr.HandlePacket("entity_move_look", map[string]any{"entityId": int32(7), "yaw": int8(64), "move": map[string]any{"onGround": true, "steps": []any{
			map[string]any{"dX": int16(4096), "dY": int16(-2048)}, map[string]any{"dX": int16(-1024), "dZ": int16(2048)},
		}}})
		e, _ := tr.Get(7)
		if e.X != 1.75 || e.Y != 1.5 || e.Z != 3.5 || !e.OnGround || e.Yaw != 90 {
			t.Errorf("%d 分步移动 %+v", p, e)
		}
		tr.HandlePacket("sync_entity_position", map[string]any{"entityId": int32(7), "steps": []any{
			map[string]any{"x": 5, "y": 6, "z": 7}, map[string]any{"x": 8, "y": 9, "z": 10},
		}})
		if e, _ = tr.Get(7); e.X != 8 || e.Y != 9 || e.Z != 10 {
			t.Errorf("%d 分步绝对位置 %+v", p, e)
		}
	}
}

func TestLegacyObjectVelocity(t *testing.T) {
	// 实体 7，物体类型 2，附加数据非零，三个有符号速度分量按 1/8000 方块编码。
	body := []byte{7, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0x0f, 0xa0, 0xe0, 0xc0, 0x07, 0xd0}
	for _, p := range []int32{4, 5} {
		r, err := version.NewRegistry().Load(p)
		if err != nil {
			t.Fatal(err)
		}
		conn := session.NewVersionedConn(nil, r, p)
		fields, ok, err := conn.DecodeClientbound("spawn_entity", body)
		if err != nil || !ok {
			t.Fatalf("%d 生成包解码异常 %v", p, err)
		}
		tr := NewTrackerForVersion(p)
		tr.HandlePacket("spawn_entity", fields)
		e, ok := tr.Get(7)
		if !ok || e.DX != 0.5 || e.DY != -1 || e.DZ != 0.25 {
			t.Errorf("%d 丢失物体初速度 %+v", p, e)
		}
		if p == 5 {
			tr.HandlePacket("entity_velocity", map[string]any{"entityId": int32(7), "velocity": map[string]any{"x": int16(-4000)}})
			if e, _ := tr.Get(7); e.DX != -0.5 || e.DY != 0 {
				t.Error("协议 5 的独立速度包仍应使用向量布局")
			}
		}
	}
}
