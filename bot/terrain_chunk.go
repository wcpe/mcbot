package bot

import (
	"encoding/binary"
	"math"
	"math/bits"
	"sort"

	"github.com/wcpe/mcbot/bot/internal/terrain"
	"github.com/wcpe/mcproto/profile"
)

// 列高度无法区分脚下地面、头顶树冠和洞顶。每个非均匀区段只保留碰撞位图及
// 非标准高度，绝不持有网络包切片。全空气、整层实体块不分配位图。
type terrainChunk struct {
	bottom int
	layers [24]*terrainLayer
}

type terrainLayer struct {
	solid [256]uint16
	// 湖面和河床交界常有数千格水。按列存位图，不为每个液体格分配索引。
	fluid *[256]uint16
	// 非标准碰撞形状按格子索引递增存储。稀疏时无需为 4096 格逐一分配。
	details []uint32
	uniform uint16
}

var solidLayer = filledLayer(16)
var waterLayer = filledLayer(terrain.Fluid)

func filledLayer(height uint16) *terrainLayer {
	l := &terrainLayer{uniform: height}
	for i := range l.solid {
		l.solid[i] = 0xffff
	}
	return l
}

func (l *terrainLayer) height(index int) uint16 {
	if l.fluid != nil && l.fluid[index&255]&(1<<(index>>8)) != 0 {
		return terrain.Fluid
	}
	if len(l.details) != 0 {
		i := sort.Search(len(l.details), func(i int) bool { return l.details[i]>>16 >= uint32(index) })
		if i < len(l.details) && l.details[i]>>16 == uint32(index) {
			return uint16(l.details[i])
		}
	}
	if l.uniform != 0 {
		return l.uniform
	}
	return 16
}

// 单格变化时对共享的整层按需复制。只有特殊高度需要调整附加表。
func (c *terrainChunk) change(x, y, z int32, h uint16) {
	iy := int(y) - c.bottom
	if iy < 0 || iy >= len(c.layers)*16 {
		return
	}
	n := iy >> 4
	col := int(z&15)*16 + int(x&15)
	l := c.layers[n]
	if l == nil {
		if h == 0 {
			return
		}
		l = &terrainLayer{}
		c.layers[n] = l
	} else if l == solidLayer || l == waterLayer {
		if h == l.uniform {
			return
		}
		l = &terrainLayer{solid: l.solid, uniform: l.uniform}
		c.layers[n] = l
	}
	bit := uint16(1) << (iy & 15)
	if h == 0 {
		l.solid[col] &^= bit
	} else {
		l.solid[col] |= bit
	}
	if h == terrain.Fluid && l.uniform != terrain.Fluid {
		if l.fluid == nil {
			l.fluid = &[256]uint16{}
		}
		l.fluid[col] |= bit
	} else if l.fluid != nil {
		l.fluid[col] &^= bit
	}
	index := uint32((iy&15)*256 + col)
	i := sort.Search(len(l.details), func(i int) bool { return l.details[i]>>16 >= index })
	found := i < len(l.details) && l.details[i]>>16 == index
	def := l.uniform
	if def == 0 {
		def = 16
	}
	if h == 0 || h == def || h == terrain.Fluid {
		if found {
			l.details = append(l.details[:i], l.details[i+1:]...)
		}
		return
	}
	if !found {
		l.details = append(l.details, 0)
		copy(l.details[i+1:], l.details[i:])
	}
	l.details[i] = index<<16 | uint32(h)
}

// ground 查询不高于上限的最近支撑。不将已加载区块里的虚空当成地面。
func (c *terrainChunk) ground(col int, limit float64) (float64, bool) {
	return c.groundIn(col, limit, footprint{minX: 0, minZ: 0, maxX: 1, maxZ: 1})
}

func (c *terrainChunk) groundIn(col int, limit float64, feet footprint) (float64, bool) {
	y := min(int(math.Floor(limit))-c.bottom, len(c.layers)*16-1)
	for ; y >= 0; y = (y &^ 15) - 1 {
		l := c.layers[y>>4]
		if l == nil {
			continue
		}
		mask := l.solid[col] & (0xffff >> (15 - (y & 15)))
		for mask != 0 {
			n := bits.Len16(mask) - 1
			h := l.height(n*256 + col)
			base := float64(c.bottom + (y &^ 15) + n)
			if h > terrain.Fluid {
				// 同一楼梯的踏面高度取决于脚印覆盖了哪一级。
				best := math.Inf(-1)
				for _, box := range terrain.Boxes(h) {
					top := base + box.MaxY
					if top <= limit+collisionEpsilon && top > best && feet.touches(box) {
						best = top
					}
				}
				if !math.IsInf(best, -1) {
					return best, false
				}
			} else {
				top := base + float64(h)/16
				if h == terrain.Fluid {
					top = base + .6
				}
				if top <= limit+collisionEpsilon {
					return top, h == terrain.Fluid
				}
			}
			mask &^= 1 << n
		}
	}
	return math.Inf(-1), false
}

func (c *terrainChunk) fluidAt(col, y int) bool {
	dy := y - c.bottom
	if dy < 0 || dy >= len(c.layers)*16 {
		return false
	}
	l := c.layers[dy>>4]
	return l != nil && l.solid[col]&(1<<(dy&15)) != 0 && l.height((dy&15)*256+col) == terrain.Fluid
}

func (c *terrainChunk) blocked(col int, feet, head float64, area footprint) bool {
	start := max(0, int(math.Floor(feet))-c.bottom-1)
	end := min(len(c.layers)*16, int(math.Ceil(head-1e-7))-c.bottom)
	for i := start; i < end; i++ {
		l := c.layers[i>>4]
		if l == nil || l.solid[col]&(1<<(i&15)) == 0 {
			continue
		}
		h := l.height((i&15)*256 + col)
		base := float64(i + c.bottom)
		if h > terrain.Fluid {
			for _, box := range terrain.Boxes(h) {
				if base+box.MinY < head-collisionEpsilon && base+box.MaxY > feet+collisionEpsilon && area.touches(box) {
					return true
				}
			}
		} else if h != terrain.Fluid && base+float64(h)/16 > feet+collisionEpsilon {
			return true
		}
	}
	return false
}

// 从高度图后的长度限定区段读取碰撞属性，解析失败时回退到原有高度图。
// 网络协议的外层字段已由 mcproto 的 map_chunk 分派确定。
func chunkTerrain(body []byte, protocol int32) *terrainChunk {
	heights := terrain.Heights(protocol)
	if len(heights) == 0 || len(body) < 9 {
		return nil
	}
	buf := body[8:]
	if profile.For(protocol).Chunks == profile.TypedHeight {
		n, used := readVarintBytes(buf)
		if used == 0 || n > 64 {
			return nil
		}
		buf = buf[used:]
		for i := 0; i < n; i++ {
			_, n1 := readVarintBytes(buf)
			if n1 == 0 {
				return nil
			}
			size, n2 := readVarintBytes(buf[n1:])
			if n2 == 0 || size > (len(buf)-n1-n2)/8 {
				return nil
			}
			buf = buf[n1+n2+8*size:]
		}
	} else {
		start := 1
		if !profile.For(protocol).AnonymousNBT {
			if len(buf) < 3 {
				return nil
			}
			start = 3 + int(binary.BigEndian.Uint16(buf[1:]))
		}
		if start >= len(buf) || buf[0] != 10 {
			return nil
		}
		end, err := skipNBTPayload(buf, start, 10)
		if err != nil || end > len(buf) {
			return nil
		}
		buf = buf[end:]
	}
	length, n := readVarintBytes(buf)
	if n == 0 || length <= 0 || length > len(buf)-n {
		return nil
	}
	return decodeTerrain(buf[n:n+length], protocol, heights)
}

func decodeTerrain(data []byte, protocol int32, heights []uint16) *terrainChunk {
	var out terrainChunk
	count, single := 0, 0
	for len(data) > 0 {
		// 旧格式的区段估算用格数 4096 计算长度前缀，写出时用实际 long 数。
		// 单值区段的零个 long 只占一个字节，预留缓冲区因此可能每段多一个零。
		// 仅在完整读完已知世界高度后接受精确数量的补零，不能裁掉调色板中的零。
		if profile.For(protocol).Chunks != profile.TypedHeight && (count == 16 || count == len(out.layers)) && len(data) == single {
			for _, v := range data {
				if v != 0 {
					return nil
				}
			}
			break
		}
		// Paper 重算区段时会分别累计非空气方块和流体，同一格可能计两次。
		// 包里的计数不参与寻址，实际可读取的格数始终由下方调色板和位数组决定。
		if count >= len(out.layers) || len(data) < 3 || binary.BigEndian.Uint16(data) > 2*4096 {
			return nil
		}
		if data[2] == 0 {
			single++
		}
		blocks, rest, ok := readVolume(data[2:], protocol, true, heights)
		if !ok {
			return nil
		}
		_, data, ok = readVolume(rest, protocol, false, heights)
		if !ok {
			return nil
		}
		out.layers[count] = blocks
		count++
	}
	switch count {
	case 24:
		out.bottom = -64
	case 16:
		out.bottom = 0
	default:
		return nil
	}
	return &out
}

// 调色板中的不同状态往往对应同样的物理高度。统一高度的区段直接跳过位数组。
// 生物群系只跨过长度，不展开。旧协议显式携带 long 数，新协议由位宽推算。
func readVolume(data []byte, protocol int32, blocks bool, heights []uint16) (*terrainLayer, []byte, bool) {
	if len(data) == 0 {
		return nil, nil, false
	}
	width := int(data[0])
	data = data[1:]
	size, maxBits := 64, 3
	if blocks {
		size, maxBits = 4096, 8
	}
	if width > 16 || blocks && width != 0 && width < 4 {
		return nil, nil, false
	}
	var palette [256]uint16
	psize := 0
	uniform := width <= maxBits
	if uniform {
		psize = 1
		if width != 0 {
			l, n := readVarintBytes(data)
			if n == 0 || l == 0 || l > 1<<width {
				return nil, nil, false
			}
			psize = l
			data = data[n:]
		}
		for i := 0; i < psize; i++ {
			id, n := readVarintBytes(data)
			if n == 0 {
				return nil, nil, false
			}
			data = data[n:]
			if blocks {
				if id >= len(heights) {
					return nil, nil, false
				}
				palette[i] = heights[id]
				if palette[i] != palette[0] {
					uniform = false
				}
			}
		}
	}
	step, words := 0, 0
	if width > 0 {
		step = 64 / width
		words = (size + step - 1) / step
	}
	if profile.For(protocol).Chunks != profile.TypedHeight {
		reported, n := readVarintBytes(data)
		if n == 0 || reported != words {
			return nil, nil, false
		}
		data = data[n:]
	}
	if words > len(data)/8 {
		return nil, nil, false
	}
	rest := data[words*8:]
	if !blocks {
		return nil, rest, true
	}
	if uniform {
		switch palette[0] {
		case 0:
			return nil, rest, true
		case 16:
			return solidLayer, rest, true
		case terrain.Fluid:
			return waterLayer, rest, true
		default:
			return filledLayer(palette[0]), rest, true
		}
	}
	l := &terrainLayer{}
	mask := (uint64(1) << width) - 1
	index := 0
	for w := 0; w < words; w++ {
		v := binary.BigEndian.Uint64(data[w*8:])
		for j := 0; j < step && index < 4096; j++ {
			code := int(v & mask)
			var h uint16
			if psize != 0 {
				if code >= psize {
					return nil, nil, false
				}
				h = palette[code]
			} else {
				if code >= len(heights) {
					return nil, nil, false
				}
				h = heights[code]
			}
			if h != 0 {
				l.solid[index&255] |= 1 << (index >> 8)
				if h == terrain.Fluid {
					if l.fluid == nil {
						l.fluid = &[256]uint16{}
					}
					l.fluid[index&255] |= 1 << (index >> 8)
				} else if h != 16 {
					l.details = append(l.details, uint32(index)<<16|uint32(h))
				}
			}
			index++
			v >>= width
		}
	}
	return l, rest, true
}
