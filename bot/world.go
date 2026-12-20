// Package bot 世界模型：heightmap 地面高度表与 vanilla 对齐的重力落地模拟。
// 背景：服务端反作弊对悬空不下落的玩家按 flying 踢出——无重力模拟的
// 压测 bot 一旦走出地面边缘或被传送到空中即必死。这里不做完整方块世界
// （成本与内存都不可承受），只解码 chunk 包的 MOTION_BLOCKING heightmap：
// 每列最高可站立面，重力积分到该面即落地。对方块精度误差（地毯/台阶/雪）
// 按压测机器人用途可接受。
package bot

import (
	"encoding/binary"
	"fmt"
	"sync"
)

// WorldStore 地面高度表：chunk 列 → 256 列站立面 y（脚所在高度）。
type WorldStore struct {
	mu     sync.RWMutex
	chunks map[uint64]*[256]int16
	// radius 追踪半径（chunk）——只为移动物理服务，远处 chunk 不值得内存。
	radius int32
}

// NewWorldStore 创建高度表。半径 5 覆盖游走日常活动范围（11×11 chunk ≈ 28KB）。
func NewWorldStore() *WorldStore {
	return &WorldStore{chunks: make(map[uint64]*[256]int16), radius: 5}
}

func chunkKey(cx, cz int32) uint64 {
	return uint64(uint32(cx))<<32 | uint64(uint32(cz))
}

// SetChunk 录入一个 chunk 的站立面表（256 列，x 内层 z 外层）。
func (w *WorldStore) SetChunk(cx, cz int32, hm *[256]int16) {
	w.mu.Lock()
	w.chunks[chunkKey(cx, cz)] = hm
	w.mu.Unlock()
}

// ForgetChunk 卸载一个 chunk。
func (w *WorldStore) ForgetChunk(cx, cz int32) {
	w.mu.Lock()
	delete(w.chunks, chunkKey(cx, cz))
	w.mu.Unlock()
}

// EvictBeyond 以 (cx,cz) 为中心逐出半径外的 chunk——传送远行后调用防内存膨胀。
func (w *WorldStore) EvictBeyond(cx, cz int32) {
	w.mu.Lock()
	for k := range w.chunks {
		kx, kz := int32(k>>32), int32(k)
		dx, dz := kx-cx, kz-cz
		if dx < 0 {
			dx = -dx
		}
		if dz < 0 {
			dz = -dz
		}
		if dx > w.radius || dz > w.radius {
			delete(w.chunks, k)
		}
	}
	w.mu.Unlock()
}

// GroundY 查询方块坐标处的站立面 y（脚高度）。无数据返回 false。
func (w *WorldStore) GroundY(x, z float64) (float64, bool) {
	bx, bz := int(floorF(x)), int(floorF(z))
	cx, cz := bx>>4, bz>>4
	// 负数 chunk 坐标的位移修正：Go 的 >> 对负数是算术移位，正合 floor 语义。
	w.mu.RLock()
	hm, ok := w.chunks[chunkKey(int32(cx), int32(cz))]
	w.mu.RUnlock()
	if !ok || hm == nil {
		return 0, false
	}
	lx, lz := bx&15, bz&15
	return float64(hm[lz*16+lx]), true
}

func floorF(v float64) float64 {
	i := int(v)
	if v < float64(i) {
		return float64(i - 1)
	}
	return float64(i)
}

// ParseChunkHeightmap 从 map_chunk 包体（包 id 已剥离）解出 chunk 坐标与
// MOTION_BLOCKING 站立面表。770+ heightmaps 从 NBT 改为类型化数组，
// 两格式按协议号分派；9 bit/列 对应 1.18+ 384 格世界高度。
func ParseChunkHeightmap(body []byte, protocol int32) (int32, int32, *[256]int16, error) {
	if len(body) < 8 {
		return 0, 0, nil, fmt.Errorf("包体过短")
	}
	cx := int32(binary.BigEndian.Uint32(body[0:4]))
	cz := int32(binary.BigEndian.Uint32(body[4:8]))
	rest := body[8:]
	var longs []int64
	var err error
	if protocol >= 770 {
		longs, err = parseHeightmapArray(rest)
	} else {
		longs, err = parseHeightmapNBT(rest)
	}
	if err != nil {
		return cx, cz, nil, err
	}
	hm := unpackHeightmap(longs)
	if hm == nil {
		return cx, cz, nil, fmt.Errorf("高度表位宽不符（longs=%d）", len(longs))
	}
	return cx, cz, hm, nil
}

// unpackHeightmap 9 bit/列解出 256 列高度。vanilla 打包条目不跨 long
// 边界：每 long 装 floor(64/9)=7 条（63 bit + 1 bit 填充），
// 256/7 上整 = 37 longs（实测真实 chunk 数据证实）。
func unpackHeightmap(longs []int64) *[256]int16 {
	const bits = 9
	const perLong = 64 / bits
	need := (256 + perLong - 1) / perLong
	if len(longs) < need {
		return nil
	}
	var out [256]int16
	for i := 0; i < 256; i++ {
		longIdx := i / perLong
		off := (i % perLong) * bits
		val := uint64(longs[longIdx]) >> uint(off)
		out[i] = int16(val & 0x1FF)
	}
	// 偏移还原：1.18+ 主世界 heightmap 按 y+64 编码（世界下界 -64），
	// 值为最高阻动方块 +1——即站立脚位。实测对照：地表 y=79 处原始值
	// 143=79+64 证实。下界/末地 256 高世界偏移不同——压测主战场是主世界，
	// 按主世界语义实现并在此登记边界。
	for i, v := range out {
		out[i] = v - 64
	}
	return &out
}

// parseHeightmapArray 770+ 格式：varint 计数 [{type varint, data varint 计数 i64 数组}]
// 找 type==4（motion_blocking）。
func parseHeightmapArray(buf []byte) ([]int64, error) {
	pos := 0
	count, n := readVarintBytes(buf[pos:])
	if n == 0 {
		return nil, fmt.Errorf("heightmap 数组计数缺失")
	}
	pos += n
	for i := 0; i < count; i++ {
		hmType, n2 := readVarintBytes(buf[pos:])
		if n2 == 0 {
			return nil, fmt.Errorf("heightmap 类型缺失")
		}
		pos += n2
		arrLen, n3 := readVarintBytes(buf[pos:])
		if n3 == 0 {
			return nil, fmt.Errorf("heightmap 数据计数缺失")
		}
		pos += n3
		if pos+arrLen*8 > len(buf) {
			return nil, fmt.Errorf("heightmap 数据截断")
		}
		if hmType == 4 {
			longs := make([]int64, arrLen)
			for j := range longs {
				longs[j] = int64(binary.BigEndian.Uint64(buf[pos+j*8 : pos+j*8+8]))
			}
			return longs, nil
		}
		pos += arrLen * 8
	}
	return nil, fmt.Errorf("无 motion_blocking 高度表")
}

// parseHeightmapNBT 763-769 格式：网络 NBT（无名 root compound）内
// MOTION_BLOCKING long 数组。最小跳过式解析，不构造完整 NBT 树。
func parseHeightmapNBT(buf []byte) ([]int64, error) {
	if len(buf) == 0 || buf[0] != 10 {
		return nil, fmt.Errorf("root 非 compound")
	}
	// chunk heightmap 的 NBT 序列化带 root 名前缀（通常空名 u16=0）——
	// 与网络匿名 NBT 不同，实测字节 0a 0000 0c... 证实。先跳过名字。
	if len(buf) < 3 {
		return nil, fmt.Errorf("root 名截断")
	}
	rootNameLen := int(binary.BigEndian.Uint16(buf[1:3]))
	pos := 3 + rootNameLen
	if pos > len(buf) {
		return nil, fmt.Errorf("root 名越界")
	}
	for pos < len(buf) {
		tag := buf[pos]
		pos++
		if tag == 0 {
			break
		}
		if pos+2 > len(buf) {
			return nil, fmt.Errorf("nbt 名截断")
		}
		nameLen := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
		pos += 2
		if pos+nameLen > len(buf) {
			return nil, fmt.Errorf("nbt 名越界")
		}
		name := string(buf[pos : pos+nameLen])
		pos += nameLen
		if tag == 12 && name == "MOTION_BLOCKING" {
			if pos+4 > len(buf) {
				return nil, fmt.Errorf("long 数组计数截断")
			}
			arrLen := int(int32(binary.BigEndian.Uint32(buf[pos : pos+4])))
			pos += 4
			if arrLen < 0 || pos+arrLen*8 > len(buf) {
				return nil, fmt.Errorf("long 数组越界")
			}
			longs := make([]int64, arrLen)
			for j := range longs {
				longs[j] = int64(binary.BigEndian.Uint64(buf[pos+j*8 : pos+j*8+8]))
			}
			return longs, nil
		}
		next, err := skipNBTPayload(buf, pos, tag)
		if err != nil {
			return nil, err
		}
		pos = next
	}
	return nil, fmt.Errorf("nbt 中无 MOTION_BLOCKING")
}

// skipNBTPayload 跳过指定 tag 的有效载荷，返回载荷后位置。
func skipNBTPayload(buf []byte, pos int, tag byte) (int, error) {
	fixed := map[byte]int{1: 1, 2: 2, 3: 4, 4: 8, 5: 4, 6: 8}
	if n, ok := fixed[tag]; ok {
		if pos+n > len(buf) {
			return 0, fmt.Errorf("nbt 定长载荷越界")
		}
		return pos + n, nil
	}
	switch tag {
	case 7: // byte array
		if pos+4 > len(buf) {
			return 0, fmt.Errorf("byte 数组计数截断")
		}
		n := int(int32(binary.BigEndian.Uint32(buf[pos : pos+4])))
		if n < 0 || pos+4+n > len(buf) {
			return 0, fmt.Errorf("byte 数组越界")
		}
		return pos + 4 + n, nil
	case 8: // string
		if pos+2 > len(buf) {
			return 0, fmt.Errorf("string 长度截断")
		}
		n := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
		if pos+2+n > len(buf) {
			return 0, fmt.Errorf("string 越界")
		}
		return pos + 2 + n, nil
	case 9: // list
		if pos+5 > len(buf) {
			return 0, fmt.Errorf("list 头截断")
		}
		elem := buf[pos]
		count := int(int32(binary.BigEndian.Uint32(buf[pos+1 : pos+5])))
		pos += 5
		for i := 0; i < count; i++ {
			next, err := skipNBTPayload(buf, pos, elem)
			if err != nil {
				return 0, err
			}
			pos = next
		}
		return pos, nil
	case 10: // compound
		for {
			if pos >= len(buf) {
				return 0, fmt.Errorf("compound 未闭合")
			}
			t := buf[pos]
			pos++
			if t == 0 {
				return pos, nil
			}
			if pos+2 > len(buf) {
				return 0, fmt.Errorf("compound 名长度截断")
			}
			nl := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
			pos += 2 + nl
			if pos > len(buf) {
				return 0, fmt.Errorf("compound 名越界")
			}
			next, err := skipNBTPayload(buf, pos, t)
			if err != nil {
				return 0, err
			}
			pos = next
		}
	case 11: // int array
		if pos+4 > len(buf) {
			return 0, fmt.Errorf("int 数组计数截断")
		}
		n := int(int32(binary.BigEndian.Uint32(buf[pos : pos+4])))
		if n < 0 || pos+4+n*4 > len(buf) {
			return 0, fmt.Errorf("int 数组越界")
		}
		return pos + 4 + n*4, nil
	case 12: // long array
		if pos+4 > len(buf) {
			return 0, fmt.Errorf("long 数组计数截断")
		}
		n := int(int32(binary.BigEndian.Uint32(buf[pos : pos+4])))
		if n < 0 || pos+4+n*8 > len(buf) {
			return 0, fmt.Errorf("long 数组越界")
		}
		return pos + 4 + n*8, nil
	}
	return 0, fmt.Errorf("未知 nbt tag %d", tag)
}

// readVarintBytes 读 varint，返回消费值与字节数（0=不足）。
func readVarintBytes(buf []byte) (int, int) {
	val := 0
	for i := 0; i < 5; i++ {
		if i >= len(buf) {
			return 0, 0
		}
		b := buf[i]
		val |= int(b&0x7F) << (7 * i)
		if b&0x80 == 0 {
			return val, i + 1
		}
	}
	return 0, 0
}

// CollideHorizontal heightmap 推导水平碰撞：目标列站立面高差超 vanilla
// 自动步进上限（0.6）即墙体阻挡，尝试轴向滑动（先 x 后 z 分解）。
// 返回碰撞裁决后的可达坐标。无 heightmap 数据的列 fail-open 放行——
// 与物理层同哲学：宁穿行不错阻（chunk 随后即达自愈）。
// 约束边界：纯 heightmap 推导无法识别悬空挑檐（头顶障碍）与水体——
// 游泳浮力需要 chunk 方块体数据解码，属已知欠账。
func (b *Bot) CollideHorizontal(nx, nz float64) (float64, float64) {
	if b.World == nil {
		return nx, nz
	}
	b.mu.Lock()
	cx, cy, cz := b.x, b.y, b.z
	b.mu.Unlock()
	pass := func(tx, tz float64) bool {
		ground, ok := b.World.GroundY(tx, tz)
		if !ok {
			return true
		}
		return ground-cy <= 0.6
	}
	if pass(nx, nz) {
		return nx, nz
	}
	// 轴向滑动分解：撞墙贴滑是 vanilla 碰撞箱的标准行为形态
	if pass(nx, cz) {
		return nx, cz
	}
	if pass(cx, nz) {
		return cx, nz
	}
	return cx, cz
}
