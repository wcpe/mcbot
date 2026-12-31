package bot

import (
	"encoding/binary"
	"math"
	"testing"
)

// 状态包由 mcproto 的当前协议表解码。此处手工构造三轴有符号偏移和速度作为独立对照。
func blastFixture(x, y, z float64, offsets [][3]int8, push [3]float32) []byte {
	var body []byte
	for _, p := range []float64{x, y, z} {
		body = binary.BigEndian.AppendUint64(body, math.Float64bits(p))
	}
	body = binary.BigEndian.AppendUint32(body, math.Float32bits(3))
	body = appendTestVarint(body, uint64(len(offsets)))
	for _, v := range offsets {
		body = append(body, byte(v[0]), byte(v[1]), byte(v[2]))
	}
	for _, p := range push {
		body = binary.BigEndian.AppendUint32(body, math.Float32bits(p))
	}
	return body
}

func TestExplosionInvalidatesFooting(t *testing.T) {
	for _, proto := range []int32{763, 764} {
		w := NewWorldStore()
		grid := &terrainChunk{bottom: -64}
		var hm [256]int16
		for z := int32(-2); z <= -1; z++ {
			for x := int32(4); x <= 5; x++ {
				grid.change(x, 84, z, 16)
				for y := int32(87); y <= 90; y++ {
					grid.change(x, y, z, 16)
				}
				hm[(z&15)*16+x] = 91
			}
		}
		w.setTerrain(0, -1, &hm, grid)
		b, _, _, _ := newMotionLoadedTestBot(t, proto, w)
		b.x, b.y, b.z, b.onGround = 5.01, 91, -1.2, true
		var gone [][3]int8
		for _, dy := range []int8{0, -1, 2, 1} {
			for _, dx := range []int8{-1, 0} {
				for _, dz := range []int8{0, 1} {
					gone = append(gone, [3]int8{dx, dy, dz})
				}
			}
		}
		packet := blastFixture(5.1, 88.5, -1.6, gone, [3]float32{})
		b.observeState("explosion", packet)
		for range 30 {
			b.physicsTick()
		}
		if !b.onGround || b.y != 85 {
			t.Fatalf("协议 %d 爆炸后仍悬在已移除的支撑上，y=%v", proto, b.y)
		}
		if h, ok := w.GroundY(b.x, b.z); !ok || h != 85 {
			t.Fatalf("高度表没有回到真实落脚面：%v", h)
		}
		if b.blockSeq != uint64(len(gone)) {
			t.Fatalf("方块事件数 %d", b.blockSeq)
		}
	}
}

func TestExplosionImpulseIsAdditiveAndBounded(t *testing.T) {
	w := newFlatGroundWorld()
	b, _, _, _ := newMotionLoadedTestBot(t, 763, w)
	b.vx, b.vy, b.vz = .125, .25, -.5
	body := blastFixture(8, 65, 8, nil, [3]float32{.25, .125, -.125})
	b.observeState("explosion", body)
	if b.vx != .375 || b.vy != .375 || b.vz != -.625 || b.onGround {
		t.Fatalf("击退没有叠加到原速度：%v %v %v", b.vx, b.vy, b.vz)
	}
	b.physicsTick()
	if b.y != 64.375 {
		t.Fatalf("未按真实速度起跳：%v", b.y)
	}
}

func TestTruncatedExplosionKeepsTerrainAndMotion(t *testing.T) {
	w := newFlatGroundWorld()
	b, _, _, _ := newMotionLoadedTestBot(t, 763, w)
	body := blastFixture(8, 64, 8, [][3]int8{{0, -1, 0}}, [3]float32{1, 1, 1})
	for i := 0; i < len(body); i++ {
		b.observeState("explosion", body[:i])
	}
	if h, _ := w.GroundY(b.x, b.z); h != 64 || b.blockSeq != 0 || b.vx != 0 || b.vy != 0 || b.vz != 0 {
		t.Fatal("残缺事件污染了碰撞状态")
	}
}
