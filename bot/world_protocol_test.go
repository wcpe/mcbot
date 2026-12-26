package bot

import (
	"encoding/binary"
	"testing"
)

func encodeHeightmapLongs(want *[256]int16) []int64 {
	longs := make([]int64, 37)
	for index := 0; index < 256; index++ {
		raw := uint64(uint16(want[index]+64)) & 0x1ff
		longs[index/7] |= int64(raw << uint((index%7)*9))
	}
	return longs
}

func appendLongArray(dst []byte, longs []int64) []byte {
	var count [4]byte
	binary.BigEndian.PutUint32(count[:], uint32(len(longs)))
	dst = append(dst, count[:]...)
	for _, value := range longs {
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], uint64(value))
		dst = append(dst, raw[:]...)
	}
	return dst
}

func namedHeightmapNBT(longs []int64) []byte {
	buf := []byte{10, 0, 0}
	// 前置字符串字段用于验证解析器能跳过其他 NBT 载荷。
	buf = append(buf, 8, 0, 1, 's', 0, 2, 'h', 'i')
	buf = append(buf, 12, 0, 15)
	buf = append(buf, []byte("MOTION_BLOCKING")...)
	buf = appendLongArray(buf, longs)
	return append(buf, 0)
}

func anonymousHeightmapNBT(longs []int64) []byte {
	buf := []byte{10}
	buf = append(buf, 8, 0, 1, 's', 0, 2, 'h', 'i')
	buf = append(buf, 12, 0, 15)
	buf = append(buf, []byte("MOTION_BLOCKING")...)
	buf = appendLongArray(buf, longs)
	return append(buf, 0)
}

type heightmapTestEntry struct {
	kind  uint64
	longs []int64
}

func typedHeightmapArray(entries ...heightmapTestEntry) []byte {
	buf := appendTestVarint(nil, uint64(len(entries)))
	for _, entry := range entries {
		buf = appendTestVarint(buf, entry.kind)
		buf = appendTestVarint(buf, uint64(len(entry.longs)))
		for _, value := range entry.longs {
			var raw [8]byte
			binary.BigEndian.PutUint64(raw[:], uint64(value))
			buf = append(buf, raw[:]...)
		}
	}
	return buf
}

func chunkBody(cx, cz int32, heightmaps []byte) []byte {
	body := make([]byte, 8)
	binary.BigEndian.PutUint32(body[0:4], uint32(cx))
	binary.BigEndian.PutUint32(body[4:8], uint32(cz))
	return append(body, heightmaps...)
}

func TestParseChunkHeightmapProtocolFormats(t *testing.T) {
	var want [256]int16
	for index := range want {
		want[index] = int16((index*53)%380 - 60)
	}
	want[0], want[1], want[255] = -64, 0, 319
	longs := encodeHeightmapLongs(&want)
	const cx, cz = int32(-17), int32(-33)

	formats := []struct {
		name     string
		protocol int32
		payload  []byte
	}{
		{name: "763_named_nbt", protocol: 763, payload: namedHeightmapNBT(longs)},
		{name: "764_anonymous_nbt", protocol: 764, payload: anonymousHeightmapNBT(longs)},
		{name: "765_anonymous_nbt", protocol: 765, payload: anonymousHeightmapNBT(longs)},
		{name: "769_anonymous_nbt", protocol: 769, payload: anonymousHeightmapNBT(longs)},
		{
			name: "770_typed_array", protocol: 770,
			payload: typedHeightmapArray(
				heightmapTestEntry{kind: 1, longs: []int64{1, 2}},
				heightmapTestEntry{kind: 4, longs: longs},
			),
		},
		{
			name: "771_typed_array", protocol: 771,
			payload: typedHeightmapArray(heightmapTestEntry{kind: 4, longs: longs}),
		},
		{
			name: "774_typed_array", protocol: 774,
			payload: typedHeightmapArray(heightmapTestEntry{kind: 4, longs: longs}),
		},
	}

	for _, test := range formats {
		t.Run(test.name, func(t *testing.T) {
			gotX, gotZ, heightmap, err := ParseChunkHeightmap(chunkBody(cx, cz, test.payload), test.protocol)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if gotX != cx || gotZ != cz {
				t.Fatalf("chunk 坐标 got (%d,%d) want (%d,%d)", gotX, gotZ, cx, cz)
			}
			if heightmap == nil {
				t.Fatal("高度表为空")
			}
			for index := 0; index < 256; index++ {
				if heightmap[index] != want[index] {
					t.Fatalf("列 %d got %d want %d", index, heightmap[index], want[index])
				}
			}
		})
	}
}

func TestParseChunkHeightmapRejectsMalformedPayloads(t *testing.T) {
	longs := make([]int64, 37)
	prefix := func(cx, cz int32) []byte {
		body := make([]byte, 8)
		binary.BigEndian.PutUint32(body[0:4], uint32(cx))
		binary.BigEndian.PutUint32(body[4:8], uint32(cz))
		return body
	}
	truncatedLongArrayCount := prefix(0, 0)
	truncatedLongArrayCount = append(truncatedLongArrayCount, 10, 0, 0, 12, 0, 15)
	truncatedLongArrayCount = append(truncatedLongArrayCount, []byte("MOTION_BLOCKING")...)
	truncatedLongArrayCount = append(truncatedLongArrayCount, 0, 0)
	cases := []struct {
		name     string
		protocol int32
		body     []byte
	}{
		{name: "short_chunk_header", protocol: 763, body: []byte{0, 0, 0, 1}},
		{name: "named_root_name_truncated", protocol: 763, body: append(prefix(0, 0), 10, 0)},
		{name: "named_root_not_compound", protocol: 763, body: append(prefix(0, 0), 9, 0, 0)},
		{name: "named_missing_motion_blocking", protocol: 763, body: append(prefix(0, 0), 10, 0, 0, 0)},
		{name: "named_long_count_truncated", protocol: 763, body: truncatedLongArrayCount},
		{name: "named_long_data_truncated", protocol: 763, body: append(prefix(0, 0), namedHeightmapNBT(longs)[:len(namedHeightmapNBT(longs))-3]...)},
		{name: "anonymous_not_compound", protocol: 764, body: append(prefix(0, 0), 0)},
		{name: "anonymous_missing_motion_blocking", protocol: 764, body: append(prefix(0, 0), 10, 0)},
		{name: "anonymous_invalid_nbt_tag", protocol: 764, body: append(prefix(0, 0), 10, 99, 0, 0, 0)},
		{name: "array_count_missing", protocol: 770, body: prefix(0, 0)},
		{name: "array_count_zero", protocol: 770, body: append(prefix(0, 0), 0)},
		{name: "array_type_missing", protocol: 770, body: append(prefix(0, 0), 1)},
		{name: "array_length_missing", protocol: 770, body: append(prefix(0, 0), 1, 4)},
		{name: "array_data_truncated", protocol: 770, body: append(prefix(0, 0), 1, 4, 37, 0, 0, 0, 0, 0, 0, 0, 0)},
		{name: "array_without_motion_blocking", protocol: 770, body: append(prefix(0, 0), 1, 1, 0)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, _, heightmap, err := ParseChunkHeightmap(test.body, test.protocol); err == nil || heightmap != nil {
				t.Fatalf("畸形载荷应失败且不返回高度表，实际 hm=%v err=%v", heightmap, err)
			}
		})
	}
}

func TestApplyBlockChangeDecodesSignedPackedPosition(t *testing.T) {
	x, y, z := int32(-30000000), int32(-64), int32(-25000000)
	const state = int64(987654321)
	packed := (uint64(uint32(x))&0x3ffffff)<<38 |
		(uint64(uint32(z))&0x3ffffff)<<12 |
		(uint64(uint32(y)) & 0xfff)
	body := make([]byte, 8)
	binary.BigEndian.PutUint64(body, packed)
	body = appendTestVarint(body, uint64(state))

	var gotX, gotY, gotZ int32
	var gotState int64
	calls := 0
	b := &Bot{
		OnBlockChange: func(px, py, pz int32, value int64) {
			gotX, gotY, gotZ, gotState = px, py, pz, value
			calls++
		},
	}
	b.applyBlockChange(body)
	if calls != 1 || gotX != x || gotY != y || gotZ != z || gotState != state {
		t.Fatalf("解码结果 (%d,%d,%d)=%d calls=%d", gotX, gotY, gotZ, gotState, calls)
	}

	b.applyBlockChange(body[:8])
	b.applyBlockChange(append(body[:8], 0x80, 0x80))
	if calls != 1 {
		t.Fatalf("含截断 varint 不得回调，实际 calls=%d", calls)
	}
	b.applyBlockChange(append(body[:8], 0))
	if calls != 2 || gotState != 0 {
		t.Fatalf("状态 0 的有效方块变更应回调，calls=%d state=%d", calls, gotState)
	}
}

func TestBlockChangeUpdatesGroundHeight(t *testing.T) {
	world := NewWorldStore()
	var heights [256]int16
	for index := range heights {
		heights[index] = 64
	}
	world.SetChunk(0, 0, &heights)
	b := &Bot{World: world}

	b.blockChanged(3, 64, 5, 1)
	if y, ok := world.GroundY(3.5, 5.5); !ok || y != 65 {
		t.Fatalf("放置方块后地面高度 got (%v,%v) want (65,true)", y, ok)
	}
	b.blockChanged(3, 64, 5, 0)
	if y, ok := world.GroundY(3.5, 5.5); !ok || y != 64 {
		t.Fatalf("破坏方块后地面高度 got (%v,%v) want (64,true)", y, ok)
	}
}

func TestUnloadChunkProtocolFieldOrder(t *testing.T) {
	setFlat := func(world *WorldStore, cx, cz int32) {
		var heights [256]int16
		for index := range heights {
			heights[index] = 64
		}
		world.SetChunk(cx, cz, &heights)
	}
	series := []struct {
		name     string
		protocol int32
		body     []byte
	}{
		{name: "763_chunkX_chunkZ", protocol: 763, body: []byte{0, 0, 0, 2, 0xff, 0xff, 0xff, 0xfd}},
		{name: "764_chunkZ_chunkX", protocol: 764, body: []byte{0xff, 0xff, 0xff, 0xfd, 0, 0, 0, 2}},
	}
	for _, test := range series {
		t.Run(test.name, func(t *testing.T) {
			world := NewWorldStore()
			setFlat(world, 2, -3)
			setFlat(world, -3, 2)
			b := &Bot{Protocol: test.protocol, World: world}
			b.unloadChunk(test.body)
			if _, ok := world.GroundY(2*16+0.5, -3*16+0.5); ok {
				t.Fatal("目标 chunk (2,-3) 应被卸载")
			}
			if _, ok := world.GroundY(-3*16+0.5, 2*16+0.5); !ok {
				t.Fatal("交换坐标后的对照 chunk (-3,2) 不应被卸载")
			}
		})
	}
}
