// Package terrain 提供物理模拟的只读方块状态表。常规平面以 1/16 格表示，特殊形状使用共享索引。
package terrain

import "sync"

// Fluid 代表流体，没有固体碰撞盒。
const Fluid = 32

// Box 是相对方块原点的碰撞范围。一个方块可有多个互不相交的部分。
type Box struct {
	MinX, MinY, MinZ, MaxX, MaxY, MaxZ float64
}

// Boxes 返回非平面形状的共享只读碰撞盒。简单高度和流体无需查表。
func Boxes(shape uint16) []Box {
	if shape <= Fluid || int(shape)-Fluid-1 >= len(shapes) {
		return nil
	}
	return shapes[shape-Fluid-1]
}

type span struct{ first, last, pattern uint16 }

// 每种协议第一次使用时才展开连续状态。分片内的机器人共享同一份索引。
func heightTable(count int, changes []span) func() []uint16 {
	return sync.OnceValue(func() []uint16 {
		table := make([]uint16, count)
		for i := range table {
			table[i] = 16
		}
		for _, r := range changes {
			p := patterns[r.pattern]
			for start := int(r.first); start <= int(r.last); start += len(p) {
				copy(table[start:], p)
			}
		}
		return table
	})
}

// Heights 返回当前协议的只读高度或形状索引。未知协议仍使用高度图。
func Heights(protocol int32) []uint16 {
	const first = 763
	if protocol < first || protocol >= first+int32(len(versions)) {
		return nil
	}
	return versions[protocol-first]()
}
