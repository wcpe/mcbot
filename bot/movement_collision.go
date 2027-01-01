package bot

import (
	"math"

	"github.com/wcpe/mcbot/bot/internal/terrain"
)

// 每一轴只检查本次包围盒扫过的网格。移动顺序与服务端一致，不能只看终点是否为空。
type travelAxis uint8

const (
	travelX travelAxis = iota
	travelY
	travelZ
)

type motionBounds struct {
	x0, y0, z0, x1, y1, z1 float64
}

func playerBounds(x, y, z float64) motionBounds {
	return motionBounds{x - playerHalf, y, z - playerHalf, x + playerHalf, y + playerHeight, z + playerHalf}
}

func overlaps(lo, hi, min, max float64) bool {
	return hi > min+collisionEpsilon && lo < max-collisionEpsilon
}

// 只裁剪沿运动方向即将接触的面，保留离开已有接触面的自由度。
func clipToFace(lo, hi, min, max, delta float64) float64 {
	if delta > 0 && hi <= min+collisionEpsilon {
		return math.Min(delta, math.Max(0, min-hi))
	}
	if delta < 0 && lo >= max-collisionEpsilon {
		return math.Max(delta, math.Min(0, max-lo))
	}
	return delta
}

func (p motionBounds) clip(axis travelAxis, v float64, box motionBounds) float64 {
	switch axis {
	case travelX:
		if overlaps(p.y0, p.y1, box.y0, box.y1) && overlaps(p.z0, p.z1, box.z0, box.z1) {
			return clipToFace(p.x0, p.x1, box.x0, box.x1, v)
		}
	case travelY:
		if overlaps(p.x0, p.x1, box.x0, box.x1) && overlaps(p.z0, p.z1, box.z0, box.z1) {
			return clipToFace(p.y0, p.y1, box.y0, box.y1, v)
		}
	case travelZ:
		if overlaps(p.x0, p.x1, box.x0, box.x1) && overlaps(p.y0, p.y1, box.y0, box.y1) {
			return clipToFace(p.z0, p.z1, box.z0, box.z1, v)
		}
	}
	return v
}

func (w *WorldStore) sweepLocked(p motionBounds, axis travelAxis, v float64) float64 {
	if v == 0 {
		return 0
	}
	// 绝对位移由传送包处理。避免异常的速度值把单次碰撞查询放大到整个世界。
	if !(math.Abs(v) <= 32) {
		return 0
	}
	box := p
	switch axis {
	case travelX:
		box.x0 += math.Min(0, v)
		box.x1 += math.Max(0, v)
	case travelY:
		box.y0 += math.Min(0, v)
		box.y1 += math.Max(0, v)
	case travelZ:
		box.z0 += math.Min(0, v)
		box.z1 += math.Max(0, v)
	}
	xEnd, zEnd := int32(floorF(box.x1-collisionEpsilon)), int32(floorF(box.z1-collisionEpsilon))
	for x := int32(floorF(box.x0 + collisionEpsilon)); x <= xEnd; x++ {
		for z := int32(floorF(box.z0 + collisionEpsilon)); z <= zEnd; z++ {
			key := chunkKey(x>>4, z>>4)
			fx, fz := float64(x), float64(z)
			col := int(z&15)*16 + int(x&15)
			grid := w.terrain[key]
			if grid == nil {
				// 高度图不提供头顶形状，不能用它制造洞顶。未知列不允许水平穿越。
				if axis != travelY {
					top := box.y1
					if hm := w.chunks[key]; hm != nil && hm[col] != unknownColumn {
						top = float64(hm[col])
					}
					v = p.clip(axis, v, motionBounds{fx, box.y0 - 1, fz, fx + 1, top, fz + 1})
				}
				continue
			}
			lo := max(0, int(floorF(box.y0+collisionEpsilon))-grid.bottom-1)
			hi := min(len(grid.layers)*16-1, int(floorF(box.y1-collisionEpsilon))-grid.bottom)
			for j := lo; j <= hi; j++ {
				l := grid.layers[j>>4]
				if l == nil || l.solid[col]&(1<<(j&15)) == 0 {
					continue
				}
				h := l.height((j&15)*256 + col)
				if h == terrain.Fluid {
					continue
				}
				y := float64(j + grid.bottom)
				if h < terrain.Fluid {
					v = p.clip(axis, v, motionBounds{fx, y, fz, fx + 1, y + float64(h)/16, fz + 1})
				} else {
					for _, part := range terrain.Boxes(h) {
						v = p.clip(axis, v, motionBounds{fx + part.MinX, y + part.MinY, fz + part.MinZ, fx + part.MaxX, y + part.MaxY, fz + part.MaxZ})
					}
				}
				if v == 0 {
					return 0
				}
			}
		}
	}
	return v
}

func (w *WorldStore) slideLocked(x, y, z, dx, dz float64) (float64, float64) {
	// 裁剪后主轴可能互换。若发生互换，再按实际会发出的位移顺序校验拐角。
	for n := 0; n < 2; n++ {
		zFirst := math.Abs(dx) < math.Abs(dz)
		if zFirst {
			dz = w.sweepLocked(playerBounds(x, y, z), travelZ, dz)
			dx = w.sweepLocked(playerBounds(x, y, z+dz), travelX, dx)
		} else {
			dx = w.sweepLocked(playerBounds(x, y, z), travelX, dx)
			dz = w.sweepLocked(playerBounds(x+dx, y, z), travelZ, dz)
		}
		if dx == 0 || dz == 0 || zFirst == (math.Abs(dx) < math.Abs(dz)) {
			break
		}
	}
	return x + dx, z + dz
}

// advanceMotion 在同一份区块状态上计算本拍位置。只在地形计算期间持读锁，不跨网络调用。
func (b *Bot) advanceMotion(stepX, stepZ float64, allowJump bool) (collision, jumped bool) {
	nx, nz := b.x+stepX+b.vx, b.z+stepZ+b.vz
	w := b.World
	if w == nil {
		b.x, b.z = nx, nz
		return false, false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	moving := nx != b.x || nz != b.z
	var from footing
	if moving {
		from = w.footingLocked(b.x, b.z, b.y, true)
		if b.onGround && (!from.known || from.floor < b.y-collisionEpsilon || from.wet) {
			b.onGround = false
		}
		if b.onGround && allowJump {
			f := w.footingLocked(nx, nz, b.y, false)
			rise := f.floor - b.y
			if f.complete && f.known && !f.wet && !f.blocked && rise > .6 && rise <= 1.25 &&
				w.sweepLocked(playerBounds(b.x, b.y, b.z), travelY, rise) >= rise-collisionEpsilon {
				b.vy, b.onGround, jumped = .42, false, true
			}
		}
	}
	b.integrateVerticalLocked()
	if !moving {
		return false, jumped
	}
	rx, rz := b.resolveHorizontalLocked(nx, nz, true)
	if rx != b.x || rz != b.z {
		level := b.y
		if b.onGround || from.wet {
			// 台阶只允许抬到真实可达的脚面，原地头顶同样需要足够空间。
			f := w.footingLocked(rx, rz, level, false)
			rise := f.floor - level
			if !f.wet && rise > 0 && rise <= .6 && w.sweepLocked(playerBounds(b.x, level, b.z), travelY, rise) >= rise-collisionEpsilon {
				level = f.floor
			}
		}
		rx, rz = w.slideLocked(b.x, level, b.z, rx-b.x, rz-b.z)
		dest := w.footingLocked(rx, rz, level, true)
		// 跳跃的净空余量不能当作额外下行台阶。下降时脚部已接近地面，
		// 仍须按滑动前后实际支撑面的高差复核，防止主动走进无法跳出的窄坑。
		if b.goal.wander && b.vx == 0 && b.vz == 0 && from.known && (!dest.known || from.floor-dest.floor > 1.25) {
			return true, jumped
		}
		if level > b.y && dest.known && !dest.wet && math.Abs(dest.floor-level) <= collisionEpsilon {
			b.y, b.vy, b.onGround = level, 0, true
		}
		if b.onGround && (!dest.known || dest.wet || dest.floor < b.y-collisionEpsilon) {
			b.onGround = false
			b.vy = -.08 * .98
		}
	}
	if math.Abs(rx-nx) > collisionEpsilon {
		b.vx = 0
		collision = true
	}
	if math.Abs(rz-nz) > collisionEpsilon {
		b.vz = 0
		collision = true
	}
	b.x, b.z = rx, rz
	return collision, jumped
}
