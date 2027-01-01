package bot

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
)

// 转服时地形常晚于第一次位置确认。缺块下探被退回后，不能每隔四拍再穿一次地板。
func TestCorrectionBeforeTerrainDoesNotRepeatShortFall(t *testing.T) {
	b, _, reg, frames := newMotionLoadedTestBot(t, 769, NewWorldStore())
	b.motionReady = false
	b.spawnCh, b.announceOnce = make(chan struct{}), make(chan struct{})
	spawn := session.PlayerPose{X: -88.5, Y: 73, Z: -348.5}
	correct := func(id int32) {
		t.Helper()
		if err := b.applyCorrection(session.PositionCorrection{ID: id, PlayerPose: spawn}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	step := func() float64 {
		t.Helper()
		now = now.Add(50 * time.Millisecond)
		b.sincePosition = 19
		packets := captureMotionStepAt(t, b, reg, frames, now)
		for i := len(packets) - 1; i >= 0; i-- {
			body := packets[i].body
			if len(body) == 25 || len(body) == 33 {
				return math.Float64frombits(binary.BigEndian.Uint64(body[8:]))
			}
		}
		t.Fatal("没有收到位置帧")
		return 0
	}
	correct(1)
	for range 20 {
		if y := step(); y != 73 {
			t.Fatalf("出生等待期提前下落 %v", y)
		}
	}
	if y := step(); math.Abs(y-72.9216) > 1e-6 {
		t.Fatalf("持续缺块未开始受限下落 %v", y)
	}
	correct(2)
	for i := 1; i <= 16; i++ {
		if y := step(); y != 73 || b.onGround {
			t.Fatalf("校正后第 %d 拍收到 y=%.4f，地形仍未到达", i, y)
		}
	}
	var hm [256]int16
	for i := range hm {
		hm[i] = 73
	}
	b.World.SetChunk(-6, -22, &hm)
	if y := step(); y != 73 || !b.onGround || b.SpawnEventSeq() != 1 {
		t.Fatalf("补块后未正确落地 y=%v ground=%v", y, b.onGround)
	}
	b.World.ForgetChunk(-6, -22)
	for range 4 {
		step()
	}
	if y := step(); y >= 73 {
		t.Fatal("行走中卸载不应重新进入出生等待")
	}
}

// 连续台阶的第二次自动跳跃要让对端有机会看到第一次落地。逐拍从对端位置帧读取高度。
func TestWanderSettlesBetweenSteps(t *testing.T) {
	w, grid := motionTestGround()
	for x := int32(9); x <= 15; x++ {
		grid.change(x, 64, 8, 16)
		if x >= 11 {
			grid.change(x, 65, 8, 16)
		}
	}
	b, _, reg, frames := newMotionLoadedTestBot(t, 769, w)
	b.x = 8.65
	now := time.Now()
	b.wanderClock.observe(100, now.Add(-time.Second))
	b.wanderClock.observe(120, now)
	b.goal = movementGoal{x: 14.5, z: b.z, speed: .215, wander: true, until: now.Add(time.Minute)}
	landed, rose := false, false
	for tick := 1; tick <= 45; tick++ {
		at := now.Add(time.Duration(tick) * 50 * time.Millisecond)
		if tick == 20 {
			b.wanderClock.observe(140, at)
		}
		b.sincePosition = 19
		for _, p := range captureMotionStepAt(t, b, reg, frames, at) {
			if len(p.body) != 25 && len(p.body) != 33 {
				continue
			}
			y := math.Float64frombits(binary.BigEndian.Uint64(p.body[8:]))
			ground := p.body[len(p.body)-1]&1 != 0
			if y == 65 && ground {
				landed = true
			}
			if landed && y > 65 {
				if tick < 20 {
					t.Fatalf("同一世界时间内连续离地，第 %d 拍 y=%.4f", tick, y)
				}
				rose = true
			}
		}
	}
	if !landed || !rose || b.x < 13 || b.y != 66 || !b.onGround {
		t.Fatalf("第二阶没有走完 x=%.3f y=%.3f", b.x, b.y)
	}
}

// 用落地后的第一帧验证限制只作用于漫游自动起跳。没有时间广播的服务器也必须能继续爬坡。
func TestWanderLandingInputAndClock(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		sinceLanding                        time.Duration
		broadcast, progress, explicit, flat bool
		wantY                               float64
	}{
		{name: "广播晚到", sinceLanding: 800 * time.Millisecond, broadcast: true, wantY: 64},
		{name: "时间更新过早", sinceLanding: 100 * time.Millisecond, broadcast: true, progress: true, wantY: 64},
		{name: "时间更新且站稳", sinceLanding: 600 * time.Millisecond, broadcast: true, progress: true, wantY: 64.42},
		{name: "无广播", sinceLanding: 500 * time.Millisecond, wantY: 64.42},
		{name: "显式行走", sinceLanding: 50 * time.Millisecond, broadcast: true, explicit: true, wantY: 64.42},
		{name: "平地", sinceLanding: 50 * time.Millisecond, broadcast: true, flat: true, wantY: 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, grid := motionTestGround()
			if !tc.flat {
				grid.change(9, 64, 8, 16)
			}
			b, _, reg, frames := newMotionLoadedTestBot(t, 769, w)
			now := time.Now()
			b.x = 8.65
			b.wanderLandedAt = now.Add(-tc.sinceLanding)
			if tc.broadcast {
				b.wanderClock.observe(40, now.Add(-2*time.Second))
				b.wanderClock.observe(60, now.Add(-time.Second))
				if tc.progress {
					b.wanderClock.observe(80, now)
				}
			}
			b.goal = movementGoal{x: 14, z: b.z, speed: .215, until: now.Add(time.Second), wander: !tc.explicit}
			b.sincePosition = 19
			packets := captureMotionStepAt(t, b, reg, frames, now)
			if tc.flat {
				assertMotionX(t, packets, 8.865)
			}
			for _, p := range packets {
				if len(p.body) != 25 && len(p.body) != 33 {
					continue
				}
				y := math.Float64frombits(binary.BigEndian.Uint64(p.body[8:]))
				if math.Abs(y-tc.wantY) > 1e-6 {
					t.Fatalf("实际高度 %.4f，期望 %.4f", y, tc.wantY)
				}
				return
			}
			t.Fatal("没有位置帧")
		})
	}
}

// 一格宽、两格深的坑在下降末段只比脚部低约 2.4 格，仍然不能主动迈进去。
// 平行对照保留落到低一级方块的能力，显式行走和击退仍由重力接管。
func TestWanderDescendingAcrossPit(t *testing.T) {
	for _, tc := range []struct {
		name             string
		depth            int
		explicit, pushed bool
		want             float64
	}{
		{name: "两格坑", depth: 2, want: 65},
		{name: "低一阶", depth: 1, want: 64},
		{name: "显式行走", depth: 2, explicit: true, want: 63},
		{name: "击退", depth: 2, pushed: true, want: 63},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, grid := motionTestGround()
			for z := int32(7); z <= 9; z++ {
				for x := int32(7); x <= 9; x++ {
					if x == 8 && z == 8 {
						continue
					}
					grid.change(x, 64, z, 16)
				}
			}
			if tc.depth == 2 {
				grid.change(8, 63, 8, 0)
			}
			b, _, reg, frames := newMotionLoadedTestBot(t, 769, w)
			b.x, b.y, b.vy, b.onGround = 8.25, 65.45, -.21, false
			now := time.Now()
			b.goal = movementGoal{x: 8.5, z: 8.5, speed: .215, until: now.Add(75 * time.Millisecond), wander: !tc.explicit}
			if tc.pushed {
				b.goal.speed = 0
				b.vx = .12
			}
			var y float64
			var grounded bool
			for tick := 1; tick <= 16; tick++ {
				b.sincePosition = 19
				for _, frame := range captureMotionStepAt(t, b, reg, frames, now.Add(time.Duration(tick)*50*time.Millisecond)) {
					if len(frame.body) == 25 || len(frame.body) == 33 {
						y = math.Float64frombits(binary.BigEndian.Uint64(frame.body[8:]))
						grounded = frame.body[len(frame.body)-1]&1 != 0
					}
				}
			}
			if !grounded || y != tc.want {
				t.Fatalf("实际落地 %.2f ground=%v，期望 %.2f", y, grounded, tc.want)
			}
		})
	}
}
