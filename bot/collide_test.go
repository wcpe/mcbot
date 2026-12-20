package bot

import "testing"

// TestCollideHorizontalWallBlock heightmap 推导水平碰撞：
// 高差超 0.6 的目标列即墙体阻挡，轴向滑动与全阻滞留行为钉版。
func TestCollideHorizontalWallBlock(t *testing.T) {
	w := NewWorldStore()
	// 平台：chunk(0,0) 站立面全 64；东侧 chunk(1,0) 站立面全 66——2 格高墙
	flat64 := &[256]int16{}
	for i := range flat64 {
		flat64[i] = 64
	}
	wall66 := &[256]int16{}
	for i := range wall66 {
		wall66[i] = 66
	}
	w.chunks[chunkKey(0, 0)] = flat64
	w.chunks[chunkKey(1, 0)] = wall66

	b := &Bot{World: w}
	b.x, b.y, b.z = 15.5, 64, 8.5

	// 正东跨入墙体列（x=16.1 属 chunk1，ground 66，高差 2>0.6）——阻挡
	nx, nz := b.CollideHorizontal(16.1, 8.5)
	if nx != 15.5 || nz != 8.5 {
		t.Errorf("墙体未阻挡: got (%.1f,%.1f)", nx, nz)
	}
	// 斜向撞墙滑动：目标 (16.1, 9.5) x 阻 z 通——滑成 (15.5, 9.5)
	nx, nz = b.CollideHorizontal(16.1, 9.5)
	if nx != 15.5 || nz != 9.5 {
		t.Errorf("轴向滑动失效: got (%.1f,%.1f) want (15.5,9.5)", nx, nz)
	}
	// 平地移动（chunk 内）——放行
	nx, nz = b.CollideHorizontal(14.0, 8.5)
	if nx != 14.0 || nz != 8.5 {
		t.Errorf("平地误阻: got (%.1f,%.1f)", nx, nz)
	}
	// heightmap 整数分辨率下半格台阶不可表达——步进语义由物理层
	// 贴地窗（±0.65）实现，碰撞层只管墙体裁决。

	// 无数据列 fail-open 放行（chunk(0,1) 未登记）
	nx, nz = b.CollideHorizontal(8.5, 17.0)
	if nx != 8.5 || nz != 17.0 {
		t.Errorf("无数据列未放行: got (%.1f,%.1f)", nx, nz)
	}
}
