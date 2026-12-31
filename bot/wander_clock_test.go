package bot

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
)

func receiveClock(b *Bot, age int64) {
	frame := binary.BigEndian.AppendUint64(nil, uint64(age))
	frame = binary.BigEndian.AppendUint64(frame, 500)
	if b.Protocol >= 768 {
		frame = append(frame, 1)
	}
	b.observeState("update_time", frame)
}

func TestWanderClockPauseAndResume(t *testing.T) {
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, newFlatGroundWorld())
	receiveClock(b, 100)
	receiveClock(b, 120)
	b.goal = movementGoal{x: 14, z: 8.5, speed: .215, until: time.Now().Add(time.Minute), wander: true}
	assertMotionX(t, captureMotionStep(t, b, s, reg, frames), 8.715)
	// 收到正常世界时间后，模拟服务端停止处理移动。客户端决策仍会不断续期。
	if err := b.motionStep(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if math.Abs(b.x-8.715) > 1e-7 {
		t.Fatalf("服端停顿时继续推进漫游坐标，x=%.3f", b.x)
	}
	receiveClock(b, 140)
	if err := b.motionStep(time.Now()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(b.x-8.93) > 1e-7 {
		t.Fatalf("恢复后必须只走当前一步，x=%.3f", b.x)
	}
}

// 用可控的时钟模拟长时间阻塞，不能累计暂停的路程，也不能停掉重力。
func TestWanderClockKeepsPhysicsAndExplicitInput(t *testing.T) {
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, newFlatGroundWorld())
	base := time.Now()
	b.wanderClock.observe(20, base.Add(-6*time.Second))
	b.wanderClock.observe(40, base.Add(-5*time.Second))
	b.goal = movementGoal{x: 14, z: 8.5, speed: .215, until: base.Add(time.Minute), wander: true}
	b.y, b.onGround, b.vy, b.vx = 66, false, -.2, .1
	captureMotionStep(t, b, s, reg, frames)
	if math.Abs(b.x-8.6) > 1e-7 || !(b.y < 66) || b.onGround {
		t.Fatalf("等待同步时应保留击退和下落，x=%.4f y=%.4f", b.x, b.y)
	}
	for range 24 {
		captureMotionStep(t, b, s, reg, frames)
	}
	if math.Abs(b.y-64) > 1e-7 || !b.onGround {
		t.Fatalf("漫游停顿时未正常着陆 y=%.4f", b.y)
	}
	b.vx = 0
	b.goal.wander = false
	start := b.x
	assertMotionX(t, captureMotionStep(t, b, s, reg, frames), start+.215)
}

func TestWanderClockFallbackAndReset(t *testing.T) {
	b, s, reg, frames := newMotionLoadedTestBot(t, 769, newFlatGroundWorld())
	base := time.Now()
	b.goal = movementGoal{x: 14, z: 8.5, speed: .215, until: base.Add(time.Minute), wander: true}
	// 没有广播、只在进入世界时广播、时间重复或广播本来就稀疏的服仍可正常漫游。
	var single, duplicate, sparse wanderClock
	single.observe(20, base.Add(-5*time.Second))
	duplicate.observe(20, base.Add(-6*time.Second))
	duplicate.observe(20, base.Add(-5*time.Second))
	sparse.observe(10, base.Add(-9*time.Second))
	sparse.observe(20, base.Add(-5*time.Second))
	for _, clock := range []wanderClock{{}, single, duplicate, sparse} {
		b.wanderClock = clock
		start := b.x
		assertMotionX(t, captureMotionStep(t, b, s, reg, frames), start+.215)
	}
	b.wanderClock.observe(40, base.Add(-4*time.Second))
	start := b.x
	b.sincePosition = 19
	assertMotionX(t, captureMotionStep(t, b, s, reg, frames), start)
	b.resumeOnWorldActivity("system_chat")
	b.sincePosition = 19
	assertMotionX(t, captureMotionStep(t, b, s, reg, frames), start)
	b.resumeOnWorldActivity("block_change")
	assertMotionX(t, captureMotionStep(t, b, s, reg, frames), start+.215)
	b.wanderClock.observe(100, base.Add(-5*time.Second))
	b.wanderClock.observe(120, base.Add(-4*time.Second))
	captureMotionStep(t, b, s, reg, frames)
	if !b.waitingForProgress.Load() {
		t.Fatal("时钟停顿未生效")
	}
	b.resetWorld()
	if b.waitingForProgress.Load() || b.wanderClock != (wanderClock{}) {
		t.Fatal("新世界继承旧世界的时间")
	}
}

func TestWanderClockWorldAgeAndPacketFormat(t *testing.T) {
	for _, protocol := range []int32{763, 767, 768, 774} {
		b, _, _, _ := newMotionLoadedTestBot(t, protocol, newFlatGroundWorld())
		receiveClock(b, 100)
		if b.wanderClock.age != 100 || b.wanderClock.periodic {
			t.Fatalf("协议 %d 首帧不应限制漫游", protocol)
		}
		receiveClock(b, 120)
		if !b.wanderClock.periodic {
			t.Fatalf("协议 %d 未识别世界年龄", protocol)
		}
		before := b.wanderClock
		b.observeState("update_time", []byte{1, 2})
		if b.wanderClock != before {
			t.Fatalf("协议 %d 截断包改变了时钟", protocol)
		}
	}
}

// 覆盖一次完整的五秒服务端停顿。停顿期间定期上报真实站位，恢复后不能追赶。
func TestWanderClockFiveSecondGapOnWire(t *testing.T) {
	w := newFlatGroundWorld()
	var h [256]int16
	for j := range h {
		h[j] = 64
	}
	w.SetChunk(1, 0, &h)
	w.SetChunk(2, 0, &h)
	b, _, reg, frames := newMotionLoadedTestBot(t, 769, w)
	base := time.Now()
	b.wanderClock.observe(100, base.Add(-time.Second))
	b.wanderClock.observe(120, base)
	b.goal = movementGoal{x: 44, z: 8.5, speed: .28, until: base.Add(time.Minute), wander: true}
	start := b.x
	last := start
	received := 0
	for tick := 1; tick <= 100; tick++ {
		now := base.Add(time.Duration(tick) * 50 * time.Millisecond)
		for _, p := range captureMotionStepAt(t, b, reg, frames, now) {
			if len(p.body) != 25 && len(p.body) != 33 {
				continue
			}
			x := math.Float64frombits(binary.BigEndian.Uint64(p.body))
			if x < last || x-last > .280001 {
				t.Fatalf("突然跳步 %.3f 至 %.3f", last, x)
			}
			last = x
			received++
		}
	}
	if received < 4 || last <= start || last-start > 30*.28+1e-6 {
		t.Fatalf("停顿期间的实际包不符，收到 %d 个位置，位移 %.3f", received, last-start)
	}
	resume := base.Add(5 * time.Second)
	b.wanderClock.observe(140, resume)
	assertMotionX(t, captureMotionStepAt(t, b, reg, frames, resume.Add(50*time.Millisecond)), last+.28)
}

func TestCorrectionCallbackCanCloseAfterAck(t *testing.T) {
	b, _, _, _ := newMotionLoadedTestBot(t, 763, newFlatGroundWorld())
	b.motionReady = false
	b.announceOnce = make(chan struct{})
	b.spawnCh = make(chan struct{})
	b.wanderClock = wanderClock{last: time.Now().Add(-5 * time.Second), periodic: true}
	b.waitingForProgress.Store(true)
	b.OnPositionCorrection = func(session.PlayerPose) { b.Close() }
	done := make(chan error, 1)
	go func() {
		done <- b.applyCorrection(session.PositionCorrection{ID: 8, PlayerPose: session.PlayerPose{X: 12, Y: 65, Z: 6}})
	}()
	select {
	case err := <-done:
		if err != nil || b.SpawnEventSeq() != 1 || b.State().X != 12 || !b.conn.Closed() {
			t.Fatalf("确认或关闭未完成，err=%v，出生次数=%d", err, b.SpawnEventSeq())
		}
		if b.waitingForProgress.Load() || b.wanderClock.periodic {
			t.Fatal("传送后仍然等待旧世界进度")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("位置回调内关闭连接被锁阻塞")
	}
}
