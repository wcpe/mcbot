package bot

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// 两列地面之间的树干和树叶都要按真实方块测试，不能只用最高列的高度替代。
func motionTestGround() (*WorldStore, *terrainChunk) {
	w := newFlatGroundWorld()
	grid := &terrainChunk{bottom: -64}
	grid.layers[7] = solidLayer
	w.setTerrain(0, 0, w.chunks[0], grid)
	return w, grid
}

func TestMotionSweepsCornerBeforeAcceptingEndpoint(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		w, grid := motionTestGround()
		b, server, reg, frames := newMotionLoadedTestBot(t, 769, w)
		b.x, b.z = 8.68, 9.25
		b.vx, b.vz = .34, .12
		x, z := int32(9), int32(8)
		if reverse {
			b.x, b.z = b.z, b.x
			b.vx, b.vz = b.vz, b.vx
			x, z = z, x
		}
		grid.change(x, 64, z, 16)
		grid.change(x, 65, z, 16)
		// 目标脚印已经错开树干，但较长轴先经过它。检查对端真正收到的包。
		packets := captureMotionStep(t, b, server, reg, frames)
		found := false
		for _, p := range packets {
			if len(p.body) != 25 && len(p.body) != 33 {
				continue
			}
			px, pz := math.Float64frombits(binary.BigEndian.Uint64(p.body)), math.Float64frombits(binary.BigEndian.Uint64(p.body[16:]))
			if reverse {
				px, pz = pz, px
			}
			if px > 8.700001 || px < 8.679999 || pz <= 9.25 {
				t.Errorf("拐角处不应穿过树干，也不能停止侧向滑动，收到 %.4f / %.4f", px, pz)
			}
			found = true
		}
		if !found {
			t.Fatal("未发出沿墙滑动位置")
		}
	}
}

func TestMotionFitsBelowCanopyDuringKnockback(t *testing.T) {
	w, grid := motionTestGround()
	grid.change(8, 66, 8, 16)
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.x, b.vx, b.vy, b.onGround = 8.66, .7, .42, false
	captureMotionStep(t, b, s, reg, frames)
	if b.y > 64.200001 || b.y < 64 {
		t.Fatalf("水平离开树冠前越过了头顶，y=%v", b.y)
	}
	for range 15 {
		captureMotionStep(t, b, s, reg, frames)
	}
	if !b.onGround || b.y != 64 {
		t.Fatalf("击退后没有落到实际平面：%+v", b.State())
	}
}

func TestMotionKnockbackDoesNotTunnelThroughWall(t *testing.T) {
	w, grid := motionTestGround()
	for j := int32(64); j <= 66; j++ {
		grid.change(9, j, 8, 16)
	}
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.vx = 2.75
	captureMotionStep(t, b, s, reg, frames)
	if b.x > 8.700001 || b.vx != 0 {
		t.Fatalf("击退穿墙，x=%v vx=%v", b.x, b.vx)
	}
}

func TestMotionAvoidsImpossibleJumpUnderLowCeiling(t *testing.T) {
	w, grid := motionTestGround()
	grid.change(8, 66, 8, 16)
	grid.change(9, 64, 8, 16)
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.x = 8.68
	b.goal = movementGoal{x: 11, z: 8.5, speed: .215, until: time.Now().Add(time.Minute), wander: true}
	input, _ := reg.PacketID("play", "toServer", "player_input")
	for range 12 {
		packets := captureMotionStep(t, b, s, reg, frames)
		for _, p := range packets {
			if p.id == input && len(p.body) > 0 && p.body[0]&16 != 0 {
				t.Fatal("树下净空不足仍反复发跳跃动作")
			}
		}
		if b.y > 64.000001 || b.x > 8.700001 {
			t.Fatal("在净空不足处抬升")
		}
	}
}

func TestPartialSupportDoesNotFillEmptySpace(t *testing.T) {
	// 1.20.1 默认橡木围栏只有中间立柱。旧的整列最高面在空隙上也能托住玩家。
	w, _ := motionTestGround()
	b := &Bot{World: w, Protocol: 763, x: 8.99, y: 66.8, z: 8.99}
	b.blockChanged(8, 64, 8, 5848)
	for range 50 {
		b.physicsTick()
	}
	if !b.onGround || math.Abs(b.y-64) > 1e-6 {
		t.Fatalf("围栏空角出现虚假落脚点，y=%.3f", b.y)
	}
	b.x, b.y, b.z, b.onGround = 8.5, 66.8, 8.5, false
	for range 50 {
		b.physicsTick()
	}
	if !b.onGround || math.Abs(b.y-65.5) > 1e-6 {
		t.Fatalf("围栏中心没有正确支撑，y=%.3f", b.y)
	}
}

func TestPartialStairHasSeparateFaces(t *testing.T) {
	w, _ := motionTestGround()
	b := &Bot{World: w, Protocol: 763, x: 8.5, y: 66, z: 8.86}
	b.blockChanged(8, 64, 8, 2885)
	for range 30 {
		b.physicsTick()
	}
	if !b.onGround || math.Abs(b.y-64.5) > 1e-6 {
		t.Fatalf("楼梯下半级被当成了完整立方体，y=%.3f", b.y)
	}
}

func TestRemovedHeightOnlySupportDoesNotInventGround(t *testing.T) {
	w := newFlatGroundWorld()
	b := &Bot{World: w, x: 8.5, y: 64, z: 8.5, onGround: true}
	// 退化为高度图时，最高块以下可能是空气。树冠先从底下被移除，再移除顶层。
	for _, y := range []int32{62, 61, 63} {
		b.blockChanged(8, y, 8, 0)
	}
	for range 16 {
		b.physicsTick()
	}
	if b.onGround || b.y >= 63 {
		t.Fatalf("把已经消失的树冠下方当成新地面：y=%f ground=%t", b.y, b.onGround)
	}
	var real [256]int16
	for i := range real {
		real[i] = 60
	}
	w.SetChunk(0, 0, &real)
	for range 18 {
		b.physicsTick()
	}
	if !b.onGround || b.y != 60 {
		t.Fatalf("重新收块后未落地，y=%v", b.y)
	}
}

func TestBlastUpdatesWholeFootprintBeforeNotification(t *testing.T) {
	w, grid := motionTestGround()
	for _, x := range []int32{8, 9} {
		grid.change(x, 65, 8, 16)
	}
	b, _, _, _ := newMotionLoadedTestBot(t, 763, w)
	b.x, b.y, b.z = 9, 66, 8.5
	calls := 0
	b.OnBlockChange = func(x, y, z int32, state int64) {
		calls++
		if y != 65 || z != 8 || state != 0 {
			t.Error("爆炸通知坐标不符")
		}
		if f := w.footing(b.x, b.z, 66, true); f.floor != 64 {
			t.Errorf("同一爆炸仍有未移除的脚下支撑 %.2f", f.floor)
		}
		if b.vy <= 0 || b.onGround {
			t.Error("击退和地形未在同一拍生效")
		}
	}
	b.observeState("explosion", blastFixture(9, 65, 8, [][3]int8{{-1, 0, 0}, {0, 0, 0}}, [3]float32{0, .3, 0}))
	if calls != 2 {
		t.Fatalf("通知次数 %d", calls)
	}
	for range 32 {
		b.physicsTick()
	}
	if !b.onGround || b.y != 64 {
		t.Fatalf("爆炸击退后没有落到实际地面，y=%v", b.y)
	}
}

func TestLandingAfterHorizontalStepHasRealSupport(t *testing.T) {
	w, grid := motionTestGround()
	grid.change(9, 64, 8, 8)
	b := &Bot{World: w, x: 8.65, y: 64, z: 8.5, onGround: true}
	b.advanceMotion(.21, 0, true)
	if b.y != 64.5 || !b.onGround {
		t.Fatalf("正常半砖上阶失败：%+v", b.State())
	}
	grid.change(9, 64, 8, 0)
	for range 12 {
		b.advanceMotion(0, 0, false)
	}
	if !b.onGround || b.y != 64 {
		t.Fatalf("半砖移除后仍在空中：%+v", b.State())
	}
}

func TestOrdinaryJumpAndLowCanopyEscape(t *testing.T) {
	w, grid := motionTestGround()
	grid.change(9, 64, 8, 16)
	b := &Bot{World: w, x: 8.6, y: 64, z: 8.5, onGround: true}
	count := 0
	for range 15 {
		_, jump := b.advanceMotion(.215, 0, true)
		if jump {
			count++
		}
	}
	if count != 1 || b.x < 10.2 {
		t.Fatalf("正常单格跳跃受到影响，次数=%d x=%.2f", count, b.x)
	}
	grid.change(8, 66, 8, 16)
	b.x, b.y, b.z, b.onGround, b.vy = 8.6, 64, 8.5, true, 0
	for range 8 {
		b.advanceMotion(0, .215, true)
	}
	if b.z < 10 || !b.onGround || b.y != 64 {
		t.Fatalf("无法沿低矮通道退出：%+v", b.State())
	}
}

func BenchmarkMotionWithCanopy(b *testing.B) {
	w, grid := motionTestGround()
	for x := int32(0); x < 16; x++ {
		grid.change(x, 66, 8, 16)
	}
	mover := &Bot{World: w, Protocol: 763, x: 2, y: 64, z: 8.5, onGround: true, goal: movementGoal{wander: true}}
	b.ReportAllocs()
	dx := .215
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if mover.x > 14 {
			dx = -.215
		} else if mover.x < 2 {
			dx = .215
		}
		mover.advanceMotion(dx, 0, true)
	}
}

func TestTruncatedBlockBatchNeverChangesFooting(t *testing.T) {
	w, _ := motionTestGround()
	b := &Bot{World: w, Protocol: 763, x: 8.5, y: 64, z: 8.5}
	header := binary.BigEndian.AppendUint64(nil, 3)
	data := appendTestVarint(append(header, 2), uint64(8<<8|8<<4|15))
	b.multiBlockChange(data)
	if height, ok := w.GroundY(b.x, b.z); !ok || height != 64 || b.blockSeq != 0 {
		t.Fatal("不完整的成组更新提前移除了支撑")
	}
	b.multiBlockChange(appendTestVarint(data, uint64(9<<8|8<<4|15)))
	if height, ok := w.GroundY(b.x, b.z); !ok || height != 63 || b.blockSeq != 2 {
		t.Fatal("整组到达后地形未更新")
	}
}

func TestRemovedSupportDoesNotStartJumpOrImplyFlight(t *testing.T) {
	w, grid := motionTestGround()
	grid.change(8, 66, 8, 16)
	grid.change(9, 67, 8, 16)
	b := &Bot{World: w, Protocol: 763, x: 8.68, y: 67, z: 8.5, onGround: true}
	b.blockChanged(8, 66, 8, 0)
	_, jump := b.advanceMotion(.215, 0, true)
	if jump || b.onGround || b.vy >= 0 {
		t.Fatal("脚下方块已经消失时不能借力起跳")
	}
	for range 18 {
		b.advanceMotion(0, 0, false)
	}
	if b.y != 64 || !b.onGround {
		t.Fatalf("失去支撑后未落地，y=%v", b.y)
	}
}

func TestTerrainMovementDisabledUnchanged(t *testing.T) {
	b := &Bot{x: 5, y: 80, z: 1, vy: -.35, vx: .125}
	collided, jumped := b.advanceMotion(.25, .125, true)
	if collided || jumped || b.x != 5.375 || b.y != 80 || b.z != 1.125 || b.vy != -.35 {
		t.Fatal("未启用物理的直行行为发生变化")
	}
}
