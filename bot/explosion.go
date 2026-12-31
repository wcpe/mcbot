package bot

import "math"

// 1.20 和 1.20.2 在爆炸事件中直接提供被移除的方块，未必再逐格下发 block_change。
// 后续协议另有方块交互模式或独立方块更新，不能把同名的数据包一律当作破坏。
func (b *Bot) observeTerrainExplosion(body []byte) {
	if b.World == nil || b.Protocol < 763 || b.Protocol > 764 {
		return
	}
	m, ok, err := b.conn.DecodeClientbound("explosion", body)
	if !ok || err != nil {
		return
	}
	x, xok := m["x"].(float64)
	y, yok := m["y"].(float64)
	z, zok := m["z"].(float64)
	offsets, listOK := m["affectedBlockOffsets"].([]any)
	dx, dxok := m["playerMotionX"].(float32)
	dy, dyok := m["playerMotionY"].(float32)
	dz, dzok := m["playerMotionZ"].(float32)
	if !xok || !yok || !zok || !listOK || !dxok || !dyok || !dzok ||
		!(math.Abs(x) <= 3.2e7 && math.Abs(y) <= 2e7 && math.Abs(z) <= 3.2e7 &&
			math.Abs(float64(dx)) < 1e6 && math.Abs(float64(dy)) < 1e6 && math.Abs(float64(dz)) < 1e6) {
		return
	}
	// 负坐标以向下取整后的爆炸中心为基准，偏移是有符号的方块距离。
	bx, by, bz := int32(math.Floor(x)), int32(math.Floor(y)), int32(math.Floor(z))
	updates := make([]terrainUpdate, 0, len(offsets))
	for _, raw := range offsets {
		pos, ok := raw.(map[string]any)
		if !ok {
			return
		}
		ox, validX := pos["x"].(int8)
		oy, validY := pos["y"].(int8)
		oz, validZ := pos["z"].(int8)
		if !validX || !validY || !validZ {
			return
		}
		updates = append(updates, terrainUpdate{x: bx + int32(ox), y: by + int32(oy), z: bz + int32(oz)})
	}
	b.applyTerrainUpdates(updates, float64(dx), float64(dy), float64(dz))
}
