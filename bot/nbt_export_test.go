package bot

import "testing"

// TestParseHeightmapNBTSynthetic 合成网络 NBT 提取 MOTION_BLOCKING。
func TestParseHeightmapNBTSynthetic(t *testing.T) {
	buf := []byte{10, 0, 0}
	buf = append(buf, 1, 0, 1, 'a', 5)
	buf = append(buf, 8, 0, 1, 's', 0, 2, 'h', 'i')
	buf = append(buf, 12, 0, 15)
	buf = append(buf, []byte("MOTION_BLOCKING")...)
	buf = append(buf, 0, 0, 0, 36)
	for i := 0; i < 36; i++ {
		buf = append(buf, 0, 0, 0, 0, 0, 0, 0, byte(i))
	}
	buf = append(buf, 0)
	longs, err := parseHeightmapNBT(buf)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(longs) != 36 {
		t.Fatalf("长度 got %d", len(longs))
	}
	if longs[3] != 3 {
		t.Fatalf("值 got %d", longs[3])
	}
}

// TestParseChunkHeightmapFull 完整包体前缀：x,z + nbt。
func TestParseChunkHeightmapFull(t *testing.T) {
	body := []byte{0, 0, 0, 3, 0, 0, 0, 7} // cx=3 cz=7
	nbt := []byte{10, 0, 0, 12, 0, 15}
	nbt = append(nbt, []byte("MOTION_BLOCKING")...)
	nbt = append(nbt, 0, 0, 0, 37)
	for i := 0; i < 37; i++ {
		nbt = append(nbt, 0, 0, 0, 0, 0, 0, 0, 0)
	}
	nbt = append(nbt, 0)
	body = append(body, nbt...)
	cx, cz, hm, err := ParseChunkHeightmap(body, 763)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if cx != 3 || cz != 7 {
		t.Fatalf("坐标 got %d,%d", cx, cz)
	}
	if hm == nil {
		t.Fatal("高度表应非空")
	}
}
