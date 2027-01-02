package terrain

import (
	"testing"
)

// 对齐 minecraft-data 3.117.0 的 1.20.1 默认状态，防止形状合并抹掉台阶或把空隙填满。
func TestStateToCollisionShapes(t *testing.T) {
	v := Heights(763)
	for state, want := range map[int]uint16{0: 0, 1: 16, 80: Fluid, 11024: 8, 12372: 15, 2005: 0} {
		if v[state] != want {
			t.Fatalf("状态 %d 的平面高度为 %d，期望 %d", state, v[state], want)
		}
	}
	stair := Boxes(v[2885])
	if len(stair) != 2 || stair[0] != (Box{0, 0, 0, 1, .5, 1}) || stair[1] != (Box{0, .5, 0, 1, 1, .5}) {
		t.Fatalf("楼梯有误 %v", stair)
	}
	fence := Boxes(v[5848])
	if len(fence) != 1 || fence[0] != (Box{.375, 0, .375, .625, 1.5, .625}) {
		t.Fatalf("围栏有误 %v", fence)
	}
}

func TestTerrainTablesCoverSupportedProtocols(t *testing.T) {
	expected := map[int32]int{763: 24135, 764: 24276, 765: 26644, 766: 26684, 767: 26684, 768: 27318, 769: 27866, 770: 27914, 771: 27946, 772: 27946, 773: 29671, 774: 29671}
	if len(versions) != len(expected) {
		t.Fatalf("碰撞表条数 %d，期望 %d", len(versions), len(expected))
	}
	for id, n := range expected {
		table := Heights(id)
		if len(table) != n || table[0] != 0 || table[1] != 16 {
			t.Fatalf("协议 %d 状态表长度 %d", id, len(table))
		}
		for state, code := range table {
			if code <= Fluid {
				continue
			}
			parts := Boxes(code)
			if len(parts) == 0 {
				t.Fatalf("协议 %d 状态 %d 缺少形状", id, state)
			}
			for _, p := range parts {
				if !(p.MinX < p.MaxX && p.MinY < p.MaxY && p.MinZ < p.MaxZ) {
					t.Fatalf("协议 %d 状态 %d 非法范围 %v", id, state, p)
				}
			}
		}
	}
	if Heights(762) != nil || Heights(775) != nil {
		t.Fatal("未知协议不能使用错误的形状表")
	}
}
