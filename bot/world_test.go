package bot

import "testing"

// TestUnpackHeightmapBitPacking 9bit 跨 long 边界打包还原。
func TestUnpackHeightmapBitPacking(t *testing.T) {
	// 构造已知 256 列高度（取 9bit 值域内有符号代表性的值）
	var want [256]int16
	for i := range want {
		// 真实高度域 -60..320 分布（覆盖下界负值与高山）
		want[i] = int16((i*37)%380 - 60)
	}
	// 重新打包：vanilla 不跨 long 边界，每 long 7 条
	longs := make([]int64, 37)
	for i := 0; i < 256; i++ {
		v := uint64(uint16(want[i]+64)) & 0x1FF
		li := i / 7
		off := (i % 7) * 9
		longs[li] |= int64(v << uint(off))
	}
	got := unpackHeightmap(longs)
	if got == nil {
		t.Fatal("36 longs 应解出高度表")
	}
	for i := 0; i < 256; i++ {
		if got[i] != want[i] {
			t.Fatalf("列 %d: got %d want %d", i, got[i], want[i])
		}
	}
}

// TestGroundYLookup 站立面查询的列索引与负数坐标。
func TestGroundYLookup(t *testing.T) {
	w := NewWorldStore()
	var hm [256]int16
	hm[5*16+3] = 80 // x=3 z=5 列高 80
	w.SetChunk(0, 0, &hm)
	y, ok := w.GroundY(3.5, 5.5)
	if !ok || y != 80 {
		t.Fatalf("正坐标查询 got %v %v", y, ok)
	}
	// 负数坐标：x=-1 属 chunk -1 列 15
	w.SetChunk(-1, -1, &[256]int16{})
	var hm2 [256]int16
	hm2[15*16+15] = 66
	w.SetChunk(-1, -1, &hm2)
	y2, ok2 := w.GroundY(-0.5, -0.5)
	if !ok2 || y2 != 66 {
		t.Fatalf("负坐标查询 got %v %v", y2, ok2)
	}
	if _, ok3 := w.GroundY(500, 500); ok3 {
		t.Fatal("未载 chunk 应 false")
	}
}

// TestPhysicsFallAndLand 悬空积分下落并落地。
func TestPhysicsFallAndLand(t *testing.T) {
	w := NewWorldStore()
	var hm [256]int16
	for i := range hm {
		hm[i] = 64
	}
	w.SetChunk(0, 0, &hm)
	b := &Bot{World: w}
	b.x, b.y, b.z = 8, 80, 8
	b.vy = 0
	b.onGround = false
	ticks := 0
	for i := 0; i < 400; i++ {
		b.physicsTick()
		ticks++
		if b.onGround {
			break
		}
	}
	if !b.onGround {
		t.Fatal("400 tick 内应落地")
	}
	if b.y != 64 {
		t.Fatalf("落地高度 got %v want 64", b.y)
	}
	// 落地后保持
	b.physicsTick()
	if !b.onGround || b.y != 64 {
		t.Fatal("落地后应稳定贴地")
	}
}

// TestPhysicsStandStill 贴地站立不下坠。
func TestPhysicsStandStill(t *testing.T) {
	w := NewWorldStore()
	var hm [256]int16
	for i := range hm {
		hm[i] = 70
	}
	w.SetChunk(0, 0, &hm)
	b := &Bot{World: w}
	b.x, b.y, b.z = 8, 70, 8
	for i := 0; i < 20; i++ {
		b.physicsTick()
	}
	if !b.onGround || b.y != 70 {
		t.Fatalf("贴地应稳定 got y=%v onGround=%v", b.y, b.onGround)
	}
}

// TestPhysicsStepUp 1 格内步进自动吸上。
func TestPhysicsStepUp(t *testing.T) {
	w := NewWorldStore()
	var hm [256]int16
	for i := range hm {
		hm[i] = 64
	}
	hm[5*16+9] = 65 // x=9 z=5 高 1 格
	w.SetChunk(0, 0, &hm)
	b := &Bot{World: w}
	b.x, b.y, b.z = 9.5, 64, 5.5
	b.vy = 0
	b.physicsTick()
	if b.y != 65 || !b.onGround {
		t.Fatalf("步进应吸上 1 格 got y=%v", b.y)
	}
}
