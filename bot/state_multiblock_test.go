package bot

import (
	"encoding/binary"
	"testing"
)

func TestMultiBlockChangeSectionCoordinates(t *testing.T) {
	sectionX, sectionY, sectionZ := int32(1), int32(4), int32(-2)
	const (
		localX = int32(3)
		localY = int32(7)
		localZ = int32(5)
		state  = int32(42)
	)
	sectionZBits := uint32(sectionZ) & 0x3fffff
	packed := (uint64(uint32(sectionX)&0x3fffff) << 42) |
		(uint64(sectionZBits) << 20) |
		uint64(uint32(sectionY)&0xfffff)
	record := uint64(state)<<12 |
		uint64(localX)<<8 |
		uint64(localZ)<<4 |
		uint64(localY)

	body := make([]byte, 8, 32)
	binary.BigEndian.PutUint64(body, packed)
	body = append(body, 1)
	body = appendTestVarint(body, record)

	var gotX, gotY, gotZ int32
	var gotState int64
	changed := 0
	b := &Bot{
		World: NewWorldStore(),
		OnBlockChange: func(x, y, z int32, value int64) {
			gotX, gotY, gotZ, gotState = x, y, z, value
			changed++
		},
	}
	b.multiBlockChange(body)

	if changed != 1 {
		t.Fatalf("OnBlockChange 调用次数 %d，期望 1", changed)
	}
	if gotX != sectionX*16+localX || gotY != sectionY*16+localY || gotZ != sectionZ*16+localZ {
		t.Errorf("方块坐标 (%d,%d,%d)，期望 (%d,%d,%d)", gotX, gotY, gotZ,
			sectionX*16+localX, sectionY*16+localY, sectionZ*16+localZ)
	}
	if gotState != int64(state) {
		t.Errorf("blockState=%d，期望 %d", gotState, state)
	}
}

func appendTestVarint(dst []byte, value uint64) []byte {
	for value >= 0x80 {
		dst = append(dst, byte(value)|0x80)
		value >>= 7
	}
	return append(dst, byte(value))
}
