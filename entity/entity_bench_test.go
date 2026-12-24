package entity

import (
	"testing"

	"github.com/wcpe/mcproto/genproto/p763"
)

func benchmarkTrackerWithEntity() *Tracker {
	tracker := NewTrackerForVersion(763)
	tracker.HandlePacket("named_entity_spawn", map[string]any{
		"entityId": int32(42), "x": 100.0, "y": 64.0, "z": -200.0,
		"yaw": int8(0), "pitch": int8(0),
	})
	return tracker
}

// BenchmarkTrackerHandleTyped 测量生成结构体驱动的实体移动热路径。
func BenchmarkTrackerHandleTyped(b *testing.B) {
	tracker := benchmarkTrackerWithEntity()
	decoded := &p763.S2CRelEntityMove{EntityId: 42, DX: 4096, DY: -2048, DZ: 1024, OnGround: true}
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		tracker.HandleTyped("rel_entity_move", decoded)
	}
}

// BenchmarkTrackerHandlePacket 测量通用 map 解码值驱动的实体移动路径。
func BenchmarkTrackerHandlePacket(b *testing.B) {
	tracker := benchmarkTrackerWithEntity()
	values := map[string]any{
		"entityId": int32(42), "dX": int16(4096), "dY": int16(-2048), "dZ": int16(1024), "onGround": true,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		tracker.HandlePacket("rel_entity_move", values)
	}
}

// BenchmarkTrackerNearestTarget 测量典型视野内实体目标查询。
func BenchmarkTrackerNearestTarget(b *testing.B) {
	tracker := NewTrackerForVersion(763)
	for id := int32(1); id <= 64; id++ {
		tracker.HandlePacket("named_entity_spawn", map[string]any{
			"entityId": id, "x": float64(id), "y": 64.0, "z": float64(id % 8),
			"yaw": int8(0), "pitch": int8(0),
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		if _, _, ok := tracker.NearestTarget(0, 64, 0, 0, false); !ok {
			b.Fatal("未找到实体目标")
		}
	}
}
