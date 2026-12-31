package bot

import (
	"math"

	"github.com/wcpe/mcbot/bot/internal/terrain"
)

const (
	playerHalf       = .3
	playerHeight     = 1.8
	collisionEpsilon = 1e-7
)

// 足迹使用当前格子的局部坐标。只在水平投影有真实交集时把形状当成支撑。
type footprint struct{ minX, minZ, maxX, maxZ float64 }

func cellFootprint(x, z float64, bx, bz int32) footprint {
	dx, dz := x-float64(bx), z-float64(bz)
	return footprint{minX: dx - playerHalf, minZ: dz - playerHalf, maxX: dx + playerHalf, maxZ: dz + playerHalf}
}

func (f footprint) touches(b terrain.Box) bool {
	return f.maxX > b.MinX+collisionEpsilon && f.minX < b.MaxX-collisionEpsilon &&
		f.maxZ > b.MinZ+collisionEpsilon && f.minZ < b.MaxZ-collisionEpsilon
}

type footing struct {
	floor                         float64
	known, complete, wet, blocked bool
}

func (w *WorldStore) footing(x, z, y float64, vertical bool) footing {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.footingLocked(x, z, y, vertical)
}

// 只取实际脚印下、当前高度能到达的平面，树冠不能充当地板。纵向积分允许
// 脚印中已知的部分提供支撑，主动迈步则必须确认全部列和头顶净空。
func (w *WorldStore) footingLocked(x, z, y float64, vertical bool) footing {
	const half = playerHalf - collisionEpsilon
	minX, maxX := int32(floorF(x-half)), int32(floorF(x+half))
	minZ, maxZ := int32(floorF(z-half)), int32(floorF(z+half))
	f := footing{complete: true, floor: math.Inf(-1)}
	var columns [4]struct {
		c    *terrainChunk
		col  int
		area footprint
	}
	n := 0
	for bx := minX; bx <= maxX; bx++ {
		for bz := minZ; bz <= maxZ; bz++ {
			key := chunkKey(bx>>4, bz>>4)
			hm := w.chunks[key]
			if hm == nil {
				f.complete = false
				continue
			}
			i := int((bz&15)*16 + (bx & 15))
			if hm[i] == unknownColumn {
				f.complete = false
				continue
			}
			h, wet := float64(hm[i]), false
			if c := w.terrain[key]; c != nil {
				limit := y + 1.25
				if vertical {
					limit = y + .6
				}
				area := cellFootprint(x, z, bx, bz)
				h, wet = c.groundIn(i, limit, area)
				// 较深水域的上一层仍是流体，不能把每层都当成独立水面。
				if vertical && wet && h >= y-.4 && c.fluidAt(i, int(math.Floor(h))+1) {
					h++
				}
				columns[n].c, columns[n].col, columns[n].area = c, i, area
				n++
			} else if h > y+1.25 {
				f.blocked = true
				continue
			}
			if !f.known || h > f.floor || h == f.floor && !wet {
				f.floor, f.known, f.wet = h, true, wet
			}
		}
	}
	if !vertical {
		feet := math.Max(y, f.floor)
		for _, column := range columns[:n] {
			if column.c.blocked(column.col, feet, feet+playerHeight, column.area) {
				f.blocked = true
				break
			}
		}
	}
	return f
}

// WanderTarget 优先保留给定方向，遇到绝壁、低顶或未知地形时改走附近可达方向。
// 只供自由漫游决策调用，不改变显式寻路、跟随或战斗目标。
func (b *Bot) WanderTarget(angle float64) (float64, float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.World
	if w == nil {
		return b.x + math.Sin(angle)*12, b.z + math.Cos(angle)*12
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	bestX, bestZ, best := b.x, b.z, 0.0
	start := w.footingLocked(b.x, b.z, b.y, true)
	if !start.known || math.IsInf(start.floor, -1) {
		return b.x, b.z
	}
	// 优先直行，其余方向左右交替。连续可通行路径比单个可落脚点更可靠。
	for i := 0; i < 16; i++ {
		offset := (i + 1) / 2
		if i%2 == 0 {
			offset = -offset
		}
		heading := angle + float64(offset)*math.Pi/8
		dx, dz := math.Sin(heading), math.Cos(heading)
		y := start.floor
		distance := 0.0
		for step := 1; step <= 24; step++ {
			d := float64(step) * .5
			tx, tz := b.x+dx*d, b.z+dz*d
			f := w.footingLocked(tx, tz, y, false)
			if !f.known || !f.complete || f.blocked || f.floor < y-1.25 || f.floor > y+1.25 || (f.wet && !start.wet) {
				break
			}
			// 方向采样比实际步幅大。上阶前检查起跳点上方，斜向穿角时也检查沿途空间。
			px, pz := tx-dx*.5, tz-dz*.5
			if rise := f.floor - y; rise > 0 && !f.wet && w.sweepLocked(playerBounds(px, y, pz), travelY, rise) < rise-collisionEpsilon {
				break
			}
			// 只为眼前一格的斜向绕障做精确预判。远处按足迹估分，实际走到时逐拍检查整条路径。
			if step <= 2 && math.Abs(dx) > collisionEpsilon && math.Abs(dz) > collisionEpsilon {
				vx, vz := w.slideLocked(px, math.Max(y, f.floor), pz, tx-px, tz-pz)
				if math.Abs(vx-tx) > collisionEpsilon || math.Abs(vz-tz) > collisionEpsilon {
					break
				}
			}
			distance, y = d, f.floor
		}
		// 给原方向留出足够的优先权，避免自由漫游总是退化成沿开阔走廊折返。
		score := distance / (1 + .15*math.Abs(float64(offset)))
		if score > best {
			best = score
			bestX, bestZ = b.x+distance*dx, b.z+distance*dz
		}
		if best >= 8 {
			break
		}
	}
	return bestX, bestZ
}
