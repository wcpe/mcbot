package entity

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

const entityMetadataHealthKey = 9

func appendMetadataFloat(body []byte, key uint8, value float32) []byte {
	body = append(body, key, 3)
	var bits [4]byte
	binary.BigEndian.PutUint32(bits[:], math.Float32bits(value))
	return append(body, bits[:]...)
}

func appendMetadataByte(body []byte, key uint8, value int8) []byte {
	return append(body, key, 0, byte(value))
}

func decodeMetadataPacket(t *testing.T, protocol int32, body []byte) map[string]any {
	t.Helper()
	reg, err := version.NewRegistry().Load(protocol)
	if err != nil {
		t.Fatalf("协议 %d 装载失败: %v", protocol, err)
	}
	conn := &session.VersionedConn{Reg: reg, Protocol: protocol}
	vals, ok, err := conn.DecodeClientbound("entity_metadata", body)
	if err != nil || !ok {
		t.Fatalf("协议 %d entity_metadata 解码失败: ok=%v err=%v", protocol, ok, err)
	}
	return vals
}

func TestEntityMetadataHealthAcrossProtocols(t *testing.T) {
	for _, protocol := range []int32{763, 768, 774} {
		tr := NewTrackerForVersion(protocol)
		tr.HandlePacket("spawn_entity", map[string]any{
			"entityId": int32(42), "type": int32(100), "x": 1.0, "y": 2.0, "z": 3.0,
		})

		// 非生命值字段先到，不得改变 HealthKnown。
		unrelated := appendMetadataByte([]byte{42}, 0, 1)
		unrelated = append(unrelated, 0xFF)
		vals := decodeMetadataPacket(t, protocol, unrelated)
		if !tr.HandlePacket("entity_metadata", vals) {
			t.Fatalf("协议 %d 未识别 entity_metadata", protocol)
		}
		if e, _ := tr.Get(42); e.HealthKnown {
			t.Fatalf("协议 %d 无关 metadata 误标 HealthKnown: %+v", protocol, e)
		}

		body := appendMetadataByte([]byte{42}, 0, 1)
		body = appendMetadataFloat(body, entityMetadataHealthKey, 14.5)
		body = append(body, 0xFF)
		vals = decodeMetadataPacket(t, protocol, body)
		if !tr.HandlePacket("entity_metadata", vals) {
			t.Fatalf("协议 %d 未识别含生命值的 entity_metadata", protocol)
		}
		e, _ := tr.Get(42)
		if !e.HealthKnown || e.Health != 14.5 || e.Dead {
			t.Fatalf("协议 %d 生命值解析错误: %+v", protocol, e)
		}
	}
}

func TestEntityMetadataZeroHealthMarksDead(t *testing.T) {
	tr := NewTrackerForVersion(774)
	tr.HandlePacket("spawn_entity", map[string]any{
		"entityId": int32(7), "type": int32(100), "x": 0.0, "y": 64.0, "z": 0.0,
	})
	body := appendMetadataFloat([]byte{7}, entityMetadataHealthKey, 0)
	body = append(body, 0xFF)
	vals := decodeMetadataPacket(t, 774, body)
	if !tr.HandlePacket("entity_metadata", vals) {
		t.Fatal("未识别 entity_metadata")
	}
	e, _ := tr.Get(7)
	if !e.HealthKnown || e.Health != 0 || !e.Dead {
		t.Fatalf("零生命值未标记死亡: %+v", e)
	}
	if e.Attackable(0) {
		t.Fatal("零生命值实体仍可作为攻击目标")
	}
}

func TestEntityMetadataUnknownEntityIsConsumed(t *testing.T) {
	tr := NewTrackerForVersion(763)
	body := appendMetadataFloat([]byte{99}, entityMetadataHealthKey, 5)
	body = append(body, 0xFF)
	vals := decodeMetadataPacket(t, 763, body)
	if !tr.HandlePacket("entity_metadata", vals) {
		t.Fatal("未知实体的 entity_metadata 应被消费而非回退")
	}
}
