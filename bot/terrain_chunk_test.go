package bot

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot/internal/terrain"
)

// 构造主世界中的一片石地，y=63 是实心地板，y=70 是一整层树冠。
// 高度图所有列都只报告 71，必须使用区段才能在树下落地和通行。
func underCanopyChunk(protocol int32, width byte) []byte {
	var top [256]int16
	for i := range top {
		top[i] = 71
	}
	longs := encodeHeightmapLongs(&top)
	var prefix []byte
	switch {
	case protocol == 763:
		prefix = namedHeightmapNBT(longs)
	case protocol < 770:
		prefix = anonymousHeightmapNBT(longs)
	default:
		prefix = typedHeightmapArray(heightmapTestEntry{kind: 1, longs: longs}, heightmapTestEntry{kind: 4, longs: longs})
	}
	sections := []byte{}
	for n := 0; n < 24; n++ {
		if n == 7 || n == 8 {
			sections = append(sections, 1, 0, width)
			if width == 4 {
				sections = append(sections, 2, 0, 1)
			}
			step := 64 / int(width)
			count := (4096 + step - 1) / step
			if protocol < 770 {
				sections = appendTestVarint(sections, uint64(count))
			}
			for k := 0; k < count; k++ {
				var word uint64
				for i := 0; i < step; i++ {
					y := (k*step+i)/256 + n*16 - 64
					if y == 63 || y == 70 {
						word |= 1 << uint(i*int(width))
					}
				}
				sections = binary.BigEndian.AppendUint64(sections, word)
			}
		} else {
			sections = append(sections, 0, 0, 0, 0)
			if protocol < 770 {
				sections = append(sections, 0)
			}
		}
		sections = append(sections, 0, 0)
		if protocol < 770 {
			sections = append(sections, 0)
		}
	}
	body := chunkBody(0, 0, prefix)
	body = appendTestVarint(body, uint64(len(sections)))
	return append(body, sections...)
}

func TestCanopyFallAndCollisionFromChunk(t *testing.T) {
	for _, protocol := range []int32{763, 764, 769, 770, 774} {
		for _, width := range []byte{4, 15} {
			data := underCanopyChunk(protocol, width)
			_, _, hm, err := ParseChunkHeightmap(data, protocol)
			if err != nil {
				t.Fatal(err)
			}
			grid := chunkTerrain(data, protocol)
			if grid == nil {
				t.Fatalf("未解析区段 %d/%d", protocol, width)
			}
			for i := range data {
				data[i] = 0
			}
			w := NewWorldStore()
			w.setTerrain(0, 0, hm, grid)
			b := &Bot{Protocol: protocol, World: w, x: 3.5, z: 6.5, y: 67, vy: -.1}
			for n := 0; n < 20; n++ {
				b.physicsTick()
			}
			if b.y != 64 || !b.onGround {
				t.Fatalf("树下未落地 %d/%d: %+v", protocol, width, b.State())
			}
			if x, _ := b.resolveHorizontal(4, 6.5, true); x != 4 {
				t.Fatal("树冠错误地挡住了通道")
			}
			b.blockChanged(4, 65, 6, 1)
			if x, _ := b.resolveHorizontal(4, 6.5, true); x != 3.5 {
				t.Fatal("应被头部高度的方块挡住")
			}
			b.blockChanged(4, 65, 6, 0)
			if x, _ := b.resolveHorizontal(4, 6.5, true); x != 4 {
				t.Fatal("方块移除后通道未打开")
			}
			w.ForgetChunk(0, 0)
			if w.footing(4, 6.5, 64, false).known || len(w.terrain) != 0 {
				t.Fatal("卸载后仍保留旧世界")
			}
		}
	}
}

func TestTerrainChunkTruncationFallsBack(t *testing.T) {
	packet := underCanopyChunk(763, 4)
	for _, cut := range []int{0, 1, 8, 11, 18, 59, 300, len(packet) - 1} {
		if chunkTerrain(packet[:cut], 763) != nil {
			t.Fatalf("截断的区段不能落库 %d", cut)
		}
	}
	for _, p := range [][]byte{{}, {17}, {4, 0}, {4, 99}, {0, 255, 255, 255, 255, 7}, {15, 255, 255, 255, 255, 7}} {
		if _, _, ok := readVolume(p, 763, true, terrain.Heights(763)); ok {
			t.Fatal("接受非法调色板")
		}
	}
}

func TestColumnChangeCopiesSharedLayers(t *testing.T) {
	a, b := &terrainChunk{}, &terrainChunk{}
	a.layers[3] = solidLayer
	b.layers[3] = solidLayer
	a.change(1, 63, 2, 8)
	a.change(2, 63, 2, 2)
	a.change(3, 63, 2, 0)
	for i, want := range []float64{64, 63.5, 63.125, 63} {
		got, _ := a.ground(32+i, 66)
		other, _ := b.ground(32+i, 66)
		if got != want || other != 64 {
			t.Fatalf("列 %d 改写后为 %.3f，另一块 %.3f", i, got, other)
		}
	}
	a.change(1, 63, 2, 16)
	if h, _ := a.ground(33, 66); h != 64 {
		t.Fatalf("恢复整格高度失败 %v", h)
	}
}

func TestWanderSelectsDetourAndNoVoid(t *testing.T) {
	w := newFlatGroundWorld()
	b := &Bot{World: w, x: 8.5, z: 8.5, y: 64, onGround: true}
	for i := 0; i < 16; i++ {
		w.chunks[0][i*16+9] = 69
	}
	x, z := b.WanderTarget(math.Pi / 2)
	if math.Hypot(x-b.x, z-b.z) < 3 || x >= 8.71 {
		t.Fatalf("正面被挡未找到可行侧路 %.2f %.2f", x, z)
	}
	if a, c := b.resolveHorizontal(8.75, 8.5, true); a != 8.5 || c != 8.5 {
		t.Fatal("横穿不可攀越的墙体")
	}
	w.ForgetChunk(0, 0)
	if x, z = b.WanderTarget(0); x != 8.5 || z != 8.5 {
		t.Fatal("不应把未知地形当作可达")
	}
	b.World = nil
	if x, z = b.WanderTarget(0); x != 8.5 || z != 20.5 {
		t.Fatal("关闭物理时改变了显式移动")
	}
}

func TestLoadedVoidStillFallsAndJumpRespectsCeiling(t *testing.T) {
	w := newFlatGroundWorld()
	grid := &terrainChunk{bottom: -64}
	w.setTerrain(0, 0, w.chunks[0], grid)
	b := &Bot{World: w, x: 8.5, z: 8.5, y: 64, vy: -.35}
	b.physicsTick()
	if b.y >= 64 || b.onGround {
		t.Fatal("已知虚空不能当成未知区块悬停")
	}
	grid.change(8, 63, 8, 16)
	grid.change(8, 66, 8, 16)
	b.y, b.vy = 64, .42
	b.physicsTick()
	if b.y+1.8 > 66 {
		t.Fatal("撞入天花板")
	}
}

func BenchmarkWanderRoute(b *testing.B) {
	w := newFlatGroundWorld()
	m := &Bot{World: w, x: 8.5, z: 8.5, y: 64, onGround: true}
	for i := 0; i < 16; i++ {
		w.chunks[0][i*16+9] = 69
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.WanderTarget(math.Pi / 2)
	}
}
func BenchmarkTerrainDecode(b *testing.B) {
	data := underCanopyChunk(763, 4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if chunkTerrain(data, 763) == nil {
			b.Fatal("区段解析失败")
		}
	}
}

// 主世界重生包经真实协议解码。同名代理后端在没有死亡请求时也不能共享地形。
func TestDeathRespawnRetainsOnlyConfirmedLocalTerrain(t *testing.T) {
	for _, tt := range []struct {
		name      string
		requested bool
		seed      uint64
		keep      bool
	}{
		{"death", true, 27, true}, {"transfer", false, 27, false}, {"different_seed", true, 28, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newFlatGroundWorld()
			b, _, _, frames := newMotionLoadedTestBot(t, 763, w)
			b.dimension = "minecraft:overworld"
			b.worldSeed, b.worldSeedKnown = 27, true
			b.health, b.healthKnown = 0, true
			b.jumpQueued = true
			if tt.requested {
				if err := b.Respawn(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-frames:
				case <-time.After(time.Second):
					t.Fatal("没发出重生请求")
				}
			}
			var body []byte
			for range 2 {
				body = appendTestVarint(body, uint64(len(b.dimension)))
				body = append(body, b.dimension...)
			}
			body = binary.BigEndian.AppendUint64(body, tt.seed)
			body = append(body, 0, 255, 0, 0, 0, 0, 0)
			var updates []State
			b.OnStateChange = func(s State) { updates = append(updates, s) }
			before := b.State().StateSeq
			b.observeState("respawn", body)
			if len(updates) != 1 || !updates[0].DimensionKnown || updates[0].Dimension != "minecraft:overworld" ||
				updates[0].PositionKnown || updates[0].HealthKnown || updates[0].StateSeq <= before {
				t.Fatalf("重生订阅应只发布完整的新世界状态，收到 %+v", updates)
			}
			if b.motionReady || b.onGround || b.jumpQueued || b.respawnPending {
				t.Fatal("重生后仍在使用旧位置、跳跃或重生请求")
			}
			if _, ok := w.GroundY(8.5, 8.5); ok != tt.keep {
				t.Fatalf("落脚区块保留=%v，预期 %v", ok, tt.keep)
			}
			if tt.keep {
				b.y = 68
				for range 30 {
					b.physicsTick()
				}
				if !b.onGround || b.y != 64 {
					t.Fatal("未重新发块时应在原地面正常落地")
				}
				b.observeState("respawn", body)
				if _, ok := w.GroundY(8.5, 8.5); ok {
					t.Fatal("重生意图不能跨两次世界切换")
				}
			}
		})
	}
}

func TestTruncatedRespawnClearsSubscribedWorldState(t *testing.T) {
	w := newFlatGroundWorld()
	b, _, _, _ := newMotionLoadedTestBot(t, 763, w)
	b.dimension, b.dimensionKnown = "minecraft:overworld", true
	b.worldSeedKnown, b.healthKnown, b.foodKnown = true, true, true
	var updates []State
	b.OnStateChange = func(s State) { updates = append(updates, s) }
	b.observeState("respawn", []byte{1})
	if len(updates) != 1 || updates[0].DimensionKnown || updates[0].Dimension != "" || updates[0].PositionKnown ||
		updates[0].HealthKnown || updates[0].FoodKnown || b.worldSeedKnown {
		t.Fatalf("重生包截断后不能发布旧世界或旧坐标，收到 %+v", updates)
	}
	if _, ok := w.GroundY(8.5, 8.5); ok {
		t.Fatal("未确认世界时不能继续使用旧支撑")
	}
}

func TestFluidLayerUpdatesDoNotInventGround(t *testing.T) {
	c := &terrainChunk{}
	c.layers[3] = solidLayer
	c.change(4, 63, 2, terrain.Fluid)
	if h, wet := c.ground(36, 64); !wet || math.Abs(h-63.6) > .001 {
		t.Fatalf("流体面 %v %v", h, wet)
	}
	c.change(4, 63, 2, 8)
	if h, wet := c.ground(36, 64); wet || h != 63.5 {
		t.Fatalf("台阶面 %v %v", h, wet)
	}
	c.change(4, 63, 2, 0)
	if h, wet := c.ground(36, 64); wet || h != 63 {
		t.Fatal("流体移除后支撑出错")
	}
	c.layers[4] = waterLayer
	c.change(4, 64, 2, 16)
	c.change(5, 64, 2, 0)
	if h, wet := c.ground(36, 65); wet || h != 65 {
		t.Fatal("水中放置的方块未被正确保留")
	}
	if waterLayer.height(36) != terrain.Fluid {
		t.Fatal("修改了共享水层")
	}
}

func TestWaterAscentAndExit(t *testing.T) {
	w := newFlatGroundWorld()
	c := &terrainChunk{bottom: -64}
	for x := int32(6); x <= 9; x++ {
		for y := int32(60); y <= 63; y++ {
			c.change(x, y, 8, terrain.Fluid)
		}
	}
	c.change(10, 63, 8, 16)
	w.setTerrain(0, 0, w.chunks[0], c)
	b := &Bot{World: w, x: 8.5, z: 8.5, y: 60.4}
	for range 60 {
		y := b.y
		b.physicsTick()
		if b.onGround || b.y-y > .120001 {
			t.Fatalf("水中不应落地或垂直瞬移 %.3f → %.3f", y, b.y)
		}
	}
	if math.Abs(b.y-63.6) > .02 {
		t.Fatalf("浮升被水下层边界卡住 %.3f", b.y)
	}
	b.x = 9.66
	if x, _ := b.resolveHorizontal(9.8, b.z, true); x != 9.8 {
		t.Fatal("无法从水面走到岸上")
	}
	b.x = 9.8
	b.physicsTick()
	if b.y != 64 || !b.onGround {
		t.Fatalf("上岸后没有正确落地 %+v", b.State())
	}
	b.x, b.y, b.vy = 8.5, 65, -3.4
	b.physicsTick()
	if b.y < 63.59 || b.onGround {
		t.Fatalf("快速下落穿过流体表面 %+v", b.State())
	}
}
