package bot

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// 用对端实际收到的坐标包检查移动，不以行为方法的返回值作为落地证据。
func TestMotionWaitsForMissingTerrainThenResumes(t *testing.T) {
	for _, sign := range []int{1, -1} {
		world := newFlatGroundWorld()
		b, server, reg, frames := newMotionLoadedTestBot(t, 769, world)
		b.x = 15.63
		if sign < 0 {
			b.x = .37
		}
		start := b.x
		b.goal = movementGoal{x: b.x + float64(sign)*3, z: 8.5, speed: .215, until: time.Now().Add(time.Minute)}
		// 第一步仅有脚边跨到未加载的区块，后续整只脚都会离开已知地形。
		for step := 0; step < 8; step++ {
			b.sincePosition = 19
			messages := captureMotionStep(t, b, server, reg, frames)
			assertMotionX(t, messages, start)
			if b.y != 64 || !b.onGround || b.vy != 0 {
				t.Fatalf("未知边界触发了跳跃或离地 %+v", b.State())
			}
		}
		var heights [256]int16
		for i := range heights {
			heights[i] = 64
		}
		world.SetChunk(int32(sign), 0, &heights)
		assertMotionX(t, captureMotionStep(t, b, server, reg, frames), start+float64(sign)*.215)
	}
}

func assertMotionX(t *testing.T, frames []capturedMotionFrame, want float64) {
	t.Helper()
	for _, frame := range frames {
		if len(frame.body) != 25 && len(frame.body) != 33 {
			continue
		}
		got := math.Float64frombits(binary.BigEndian.Uint64(frame.body[:8]))
		if math.Abs(got-want) > 1e-8 {
			t.Fatalf("对端收到的 x=%f，期望 %f", got, want)
		}
		return
	}
	t.Fatal("对端未收到位置包")
}

func TestMissingGroundPreservesVerticalMomentum(t *testing.T) {
	w := newFlatGroundWorld()
	b := &Bot{World: w, x: 6.5, z: 8.5, y: 70, vy: -.7}
	w.ForgetChunk(0, 0)
	b.physicsTick()
	if b.vy != -.7 || b.y != 70 || b.onGround {
		t.Fatalf("缺块时丢失下落状态 y=%v vy=%v", b.y, b.vy)
	}
	b.World = newFlatGroundWorld()
	b.physicsTick()
	if !(b.y < 70 && b.vy < -.7) {
		t.Fatalf("未恢复下落 y=%v vy=%v", b.y, b.vy)
	}
	for i := 0; i < 20; i++ {
		b.physicsTick()
	}
	if b.y != 64 || !b.onGround {
		t.Fatal("重新加载后未正确落地")
	}
}

func TestWanderAvoidsDropAndKeepsNormalWalk(t *testing.T) {
	w := newFlatGroundWorld()
	var low [256]int16
	for i := range low {
		low[i] = 55
	}
	w.SetChunk(1, 0, &low)
	b, server, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.x = 16.25
	b.WanderToward(20, 8.5, 0.35, false)
	assertMotionX(t, captureMotionStep(t, b, server, reg, frames), 16.25)
	if !b.onGround || b.y != 64 || b.vy != 0 {
		t.Fatalf("断崖触发错误跳跃 %+v", b.State())
	}
	b.WalkToward(20, 8.5, 0.35, false)
	assertMotionX(t, captureMotionStep(t, b, server, reg, frames), 16.465)
	if b.onGround || b.vy >= 0 {
		t.Fatalf("普通行走未正常下落 %+v", b.State())
	}
}

func TestUnknownTerrainStillPermitsLoadedAxis(t *testing.T) {
	b := &Bot{World: newFlatGroundWorld(), x: 15.6, y: 64, z: 5.5, onGround: true}
	x, z := b.resolveHorizontal(15.8, 5.7, true)
	if x != b.x || z != 5.7 {
		t.Fatalf("贴边滑动错误 %v,%v", x, z)
	}
	b.World = nil
	x, z = b.resolveHorizontal(15.8, 5.7, true)
	if x != 15.8 || z != 5.7 {
		t.Fatal("未启用物理时不应拦截移动")
	}
}

func TestWorldResetDropsQueuedJumpAndMotion(t *testing.T) {
	b := &Bot{World: newFlatGroundWorld(), x: 3, y: 64, z: 8, onGround: true, motionReady: true}
	if !b.Jump() {
		t.Fatal("正常贴地应接受跳跃")
	}
	b.WanderToward(10, 10, .35, true)
	b.resetWorld()
	if b.onGround || b.jumpQueued || b.goal.speed != 0 || b.motionReady {
		t.Fatal("跨服保留了上一世界的移动状态")
	}
	if _, known := b.World.GroundY(b.x, b.z); known {
		t.Fatal("旧区块未失效")
	}
}

func BenchmarkRoamTerrain(b *testing.B) {
	w := newFlatGroundWorld()
	mover := &Bot{World: w, x: 8.5, y: 64, z: 8.5, onGround: true, goal: movementGoal{wander: true}}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		x := mover.x + .215
		if mover.x > 14 {
			x = 8.5
		}
		mover.x, mover.z = mover.resolveHorizontal(x, mover.z, true)
		mover.physicsTickLocked()
	}
}

// 在高处跨出边缘时，自动跳跃不应绕过漫游的落差检查。
func TestWanderAirborneCannotSkipCliffCheck(t *testing.T) {
	w := newFlatGroundWorld()
	var low [256]int16
	for i := range low {
		low[i] = 55
	}
	w.SetChunk(1, 0, &low)
	b := &Bot{World: w, x: 16.25, z: 8.5, y: 65.1, onGround: false, goal: movementGoal{wander: true}}
	x, _ := b.resolveHorizontal(16.4, b.z, true)
	if x != b.x {
		t.Fatalf("跳跃时越过未确认的落脚点，x=%f", x)
	}
	b.vx = .15
	x, _ = b.resolveHorizontal(16.4, b.z, true)
	if x != 16.4 {
		t.Fatal("不应截断外部速度")
	}
}

// 使用与落差地形相同的高度组合，覆盖脚印同时接触低处地面和高处遮挡的情况。
func TestCorrectedFallBesideOverhang(t *testing.T) {
	w := NewWorldStore()
	var high [256]int16
	for i := range high {
		high[i] = 69
	}
	high[7*16+9] = 78
	w.SetChunk(0, 0, &high)
	b := &Bot{World: w, x: 8.85, z: 7.5, y: 69.51, vy: -.35}
	for i := 0; i < 12; i++ {
		b.physicsTick()
	}
	if !b.onGround || b.y != 69 {
		t.Fatalf("校正后应落在脚下，y=%.3f ground=%v", b.y, b.onGround)
	}
}

func TestOverhangNeverBecomesAnInventedFloor(t *testing.T) {
	b := &Bot{World: newFlatGroundWorld(), x: 8.5, z: 7.5, y: 50.5, vy: -.4}
	b.physicsTick()
	if b.onGround || b.y != 50.5 || b.vy != -.4 {
		t.Fatalf("洞穴校正不得吸到柱顶或捏造支撑 y=%v vy=%v", b.y, b.vy)
	}
}

func TestWanderCanCompleteOrdinaryJump(t *testing.T) {
	b := &Bot{World: newFlatGroundWorld(), x: 8.5, z: 7.5, y: 65.252, onGround: false, goal: movementGoal{wander: true}}
	if x, z := b.resolveHorizontal(8.7, 7.5, true); x != 8.7 || z != 7.5 {
		t.Fatalf("平地跳跃被错误拦截 x=%v z=%v", x, z)
	}
}

// 同一世界的区块消息延迟时，等待不能一直冻结玩家。用对端收到的坐标验证确实下落。
func TestMissingFootingDoesNotSuspendMotion(t *testing.T) {
	w := newFlatGroundWorld()
	b, server, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.y, b.vy, b.onGround = 65.16, -.9, false
	w.ForgetChunk(0, 0)
	initial := b.y
	for range 4 {
		b.sincePosition = 19
		captureMotionStep(t, b, server, reg, frames)
		if b.y != initial || b.vy != -.9 || b.onGround {
			t.Fatal("短暂缺块应保留原有下落速度")
		}
	}
	var received int
	for range 8 {
		prev := b.y
		packets := captureMotionStep(t, b, server, reg, frames)
		for _, p := range packets {
			if len(p.body) != 25 && len(p.body) != 33 {
				continue
			}
			y := math.Float64frombits(binary.BigEndian.Uint64(p.body[8:]))
			if y >= prev || prev-y > .100001 || p.body[len(p.body)-1]&1 != 0 {
				t.Fatalf("对端收到缺块期间的异常位置或落地位，y=%f prev=%f", y, prev)
			}
			received++
		}
	}
	if received != 8 || b.onGround || b.y >= initial-.5 {
		t.Fatalf("持续缺块时未按受限重力下落，位置包=%d，y=%.3f", received, b.y)
	}
	var heights [256]int16
	for i := range heights {
		heights[i] = 64
	}
	w.SetChunk(0, 0, &heights)
	for range 8 {
		captureMotionStep(t, b, server, reg, frames)
	}
	if b.y != 64 || !b.onGround || b.vy != 0 {
		t.Fatalf("重获地形后未正常落地，y=%f", b.y)
	}
	w.ForgetChunk(0, 0)
	b.physicsTick()
	if b.y != 64 || b.onGround {
		t.Fatal("新一次缺块应从等待窗口开始")
	}
}

func TestUnknownFootingUnderCanopyClearsUpwardImpulse(t *testing.T) {
	b := &Bot{World: newFlatGroundWorld(), x: 8.5, y: 50.5, z: 7.5, vy: .42}
	for i := 0; i < 15; i++ {
		b.physicsTick()
		if b.onGround || b.y > 50.5 || b.y < 49.2 {
			t.Fatalf("未知遮挡下不能向上穿墙或越过下落速度上限，y=%v", b.y)
		}
	}
	if b.y >= 50 {
		t.Fatalf("缺少可用地面时仍冻结在空中，y=%.3f", b.y)
	}
}
