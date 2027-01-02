package bot

import (
	"fmt"
	"math"
	"time"

	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/session"
)

// 行为只更新目标。位置积分和发包集中到同一 20Hz 循环，传送也持有同一把锁。
type movementGoal struct {
	x, z, speed, radius float64
	until               time.Time
	combat              bool
	wander              bool
}

// 校正的所有帧在同一把锁内发送，避免主动离场打断本轮确认。
func (b *Bot) confirmPosition(id int32, p session.PlayerPose) error {
	b.confirmMu.Lock()
	defer b.confirmMu.Unlock()
	// mcproto v0.17.0 在进服时只等待固定时长，并发登录时可能早于服务端首拍。
	// 仅在 Join Game 配对的首次校正前发送无坐标状态。新协议库会识别本次显式同步。
	if profile.For(b.Protocol).TeleportPose && b.conn.PendingWorldChange() == session.WorldChangeLogin {
		if err := b.conn.SendMovement(session.PlayerPose{}, false, false, false, false); err != nil {
			return err
		}
	}
	return b.conn.ConfirmPosition(id, p)
}

func (b *Bot) applyCorrection(c session.PositionCorrection) error {
	b.reconfigured = false
	if b.resumeOnPosition {
		b.resumeOnPosition = false
		if err := b.resumePlay(); err != nil {
			return err
		}
	}
	b.mu.Lock()
	p := c.Resolve(b.poseLocked(), b.Protocol)
	if !finitePose(p) {
		b.mu.Unlock()
		return fmt.Errorf("服务器校正位置或视角无效")
	}
	if err := b.confirmPosition(c.ID, p); err != nil {
		b.mu.Unlock()
		return err
	}
	b.x, b.y, b.z = p.X, p.Y, p.Z
	b.yaw, b.pit = p.Yaw, p.Pitch
	b.vx, b.vy, b.vz = p.DX, p.DY, p.DZ
	b.goal = movementGoal{}
	b.lastSent = p
	b.onGround, b.lastGround, b.lastCollision = false, false, false
	b.jumpQueued = false
	b.pursuitUntil.Store(0)
	b.sincePosition = 0
	b.missingFootingTicks = 0
	// 跨服后第一次受限下落可能被退回原位，此时 motionReady 已经为真。
	// 只有服务端重新定位到缺块处才重开有界等待，普通卸载仍走短等待。
	b.awaitingSpawnGround = b.World != nil && p.DY == 0 && (!b.motionReady || !b.hasGroundLocked())
	b.wanderLandedAt = time.Time{}
	b.wanderClock = wanderClock{}
	b.waitingForProgress.Store(false)
	b.poseSeq++
	b.stateSeq++
	spawnRound := int64(0)
	if !b.motionReady {
		b.worldSeq++
		spawnRound = b.spawnSeq.Add(1)
	}
	b.motionReady = true
	if b.World != nil {
		b.World.EvictBeyond(int32(floorF(p.X))>>4, int32(floorF(p.Z))>>4)
	}
	b.mu.Unlock()
	if b.OnPositionCorrection != nil {
		b.OnPositionCorrection(p)
	}
	if b.OnStateChange != nil {
		b.OnStateChange(b.State())
	}
	b.announceSync.Do(func() {
		close(b.spawnCh)
		close(b.announceOnce)
		if b.OnSpawn != nil {
			go func() { defer b.recoverLoop("出生通知"); b.OnSpawn() }()
		}
	})
	if spawnRound > 0 && b.OnSpawnRound != nil {
		b.OnSpawnRound(spawnRound)
	}
	return nil
}

func finitePose(p session.PlayerPose) bool {
	return math.Abs(p.X) <= 3.2e7 && math.Abs(p.Z) <= 3.2e7 && math.Abs(p.Y) <= 2e7 &&
		math.Abs(float64(p.Yaw)) <= math.MaxFloat32 && math.Abs(float64(p.Pitch)) <= math.MaxFloat32 &&
		math.Abs(p.DX) < 1e6 && math.Abs(p.DY) < 1e6 && math.Abs(p.DZ) < 1e6
}

// WalkToward 设置短期目标。调用方按决策频率续期，失联或切换行为后不会无限前行。
func (b *Bot) WalkToward(x, z, radius float64, sprint bool) {
	b.walkToward(x, z, radius, sprint, false)
}

// WanderToward 选择漫游步伐。随机目标没有到达义务，可以绕开断崖。
func (b *Bot) WanderToward(x, z, radius float64, sprint bool) {
	b.walkToward(x, z, radius, sprint, true)
}

func (b *Bot) walkToward(x, z, radius float64, sprint, wander bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.canWalkLocked() || math.Abs(x) > 3.2e7 || math.Abs(z) > 3.2e7 || math.IsNaN(x+z+radius) {
		return
	}
	speed := 0.215
	if sprint {
		speed = 0.28
	}
	b.goal = movementGoal{x: x, z: z, radius: math.Max(0, radius), wander: wander, speed: speed, until: time.Now().Add(300 * time.Millisecond)}
}

func (b *Bot) canWalkLocked() bool {
	return b.motionReady && !b.PursuitActive()
}

// StopMoving 撤销当前移动意图，保留服务器下发的击退和重力。
func (b *Bot) StopMoving() {
	b.mu.Lock()
	b.goal = movementGoal{}
	b.pursuitUntil.Store(0)
	b.mu.Unlock()
}

// Look 将真实视角与服务器同步，不覆盖并发校正后的位置。
func (b *Bot) Look(yaw, pitch float32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.setPoseLocked(b.x, b.y, b.z, yaw, pitch, false, true)
}

// SendPosition 直接上报指定坐标，自动行走使用 WalkToward。
func (b *Bot) SendPosition(x, y, z float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.setPoseLocked(x, y, z, b.yaw, b.pit, true, false)
}

// SendPositionLook 直接上报位置和视角。
func (b *Bot) SendPositionLook(x, y, z float64, yaw, pitch float32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.setPoseLocked(x, y, z, yaw, pitch, true, true)
}

func (b *Bot) setPoseLocked(x, y, z float64, yaw, pitch float32, move, look bool) error {
	p := session.PlayerPose{X: x, Y: y, Z: z, Yaw: yaw, Pitch: pitch}
	if !finitePose(p) || pitch > 90 || pitch < -90 {
		return fmt.Errorf("位置或视角超出范围")
	}
	if err := b.conn.SendMovement(p, move, look, b.onGround, false); err != nil {
		return err
	}
	b.x, b.y, b.z, b.yaw, b.pit = x, y, z, yaw, pitch
	if move {
		b.lastSent.X, b.lastSent.Y, b.lastSent.Z = x, y, z
		b.sincePosition = 0
	}
	if look {
		b.lastSent.Yaw, b.lastSent.Pitch = yaw, pitch
	}
	b.lastGround, b.lastCollision = b.onGround, false
	return nil
}

func (b *Bot) motionLoop() {
	defer b.recoverLoop("物理循环")
	select {
	case <-b.closed:
		return
	case <-b.spawnCh:
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-b.closed:
			return
		case now := <-tick.C:
			if err := b.motionStep(now); err != nil {
				b.Close()
				return
			}
		}
	}
}

func (b *Bot) motionStep(now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.motionReady || b.configuring.Load() {
		return nil
	}
	b.physTickCount++
	if b.waitingLoad {
		if b.World == nil || b.physTickCount%20 == 0 || b.hasGroundLocked() {
			if err := b.conn.SendPlay("player_loaded", nil); err != nil {
				return err
			}
			b.waitingLoad = false
		}
	}
	sprint, collision := false, false
	var inputs byte
	alive := !b.healthKnown || b.health > 0
	jump := b.jumpQueued && alive
	b.jumpQueued = false
	if alive {
		g := b.goal
		stepX, stepZ := 0.0, 0.0
		if g.speed > 0 && now.Before(g.until) && (!g.wander || b.canWanderLocked(now)) {
			dx, dz := g.x-b.x, g.z-b.z
			d := math.Hypot(dx, dz)
			if d > g.radius+1e-5 {
				sprint = g.speed > 0.22 && (!b.healthKnown || b.food > 6)
				speed := g.speed
				if !sprint {
					speed = math.Min(speed, 0.215)
				}
				scale := math.Min(d-g.radius, speed) / d
				stepX, stepZ = dx*scale, dz*scale
				b.yaw = float32(-math.Atan2(dx, dz) * 180 / math.Pi)
				if !g.combat {
					b.pit = 0
				}
				inputs |= 1
				if sprint {
					inputs |= 64
				}
			}
		}
		if b.sprinting != sprint {
			if err := b.SetSprinting(sprint); err != nil {
				return err
			}
			b.sprinting = sprint
		}
		grounded := b.onGround
		allowJump := inputs&1 != 0 && (!g.wander || b.canWanderJumpLocked(now))
		var autoJump bool
		collision, autoJump = b.advanceMotion(stepX, stepZ, allowJump)
		if !grounded && b.onGround {
			b.wanderLandedAt = now
		}
		jump = jump || autoJump
		if b.World != nil && b.physTickCount%100 == 0 {
			b.World.EvictBeyond(int32(floorF(b.x))>>4, int32(floorF(b.z))>>4)
		}
		drag := 0.91
		if b.onGround {
			drag *= 0.6
		}
		b.vx *= drag
		b.vz *= drag
		if math.Abs(b.vx) < 0.003 {
			b.vx = 0
		}
		if math.Abs(b.vz) < 0.003 {
			b.vz = 0
		}
	}
	if jump {
		inputs |= 16
	}
	if b.sneaking {
		inputs |= 32
	}
	if b.Protocol >= 768 && inputs != b.input {
		if err := b.conn.PlayerInput(inputs); err != nil {
			return err
		}
		b.input = inputs
	}
	b.sincePosition++
	p := b.poseLocked()
	if !finitePose(p) {
		return fmt.Errorf("运动坐标无效")
	}
	last := b.lastSent
	dx, dy, dz := p.X-last.X, p.Y-last.Y, p.Z-last.Z
	moved := dx*dx+dy*dy+dz*dz > 4e-8 || b.sincePosition >= 20
	looked := p.Yaw != last.Yaw || p.Pitch != last.Pitch
	flagsChanged := b.onGround != b.lastGround || collision != b.lastCollision
	due := b.MoveHz <= 0 || b.MoveHz >= 20 || b.physTickCount*b.MoveHz/20 != (b.physTickCount-1)*b.MoveHz/20
	if (moved || looked || flagsChanged) && (due || dy != 0 || flagsChanged || b.sincePosition >= 20) {
		if err := b.conn.SendMovement(p, moved, looked, b.onGround, collision); err != nil {
			return err
		}
		if moved {
			b.lastSent.X, b.lastSent.Y, b.lastSent.Z = p.X, p.Y, p.Z
			b.sincePosition = 0
		}
		if looked {
			b.lastSent.Yaw, b.lastSent.Pitch = p.Yaw, p.Pitch
		}
		b.lastGround, b.lastCollision = b.onGround, collision
	}
	if b.Protocol >= 768 {
		return b.conn.SendPlay("tick_end", nil)
	}
	return nil
}

func (b *Bot) hasGroundLocked() bool {
	_, ok := b.World.GroundY(b.x, b.z)
	return ok
}

func (b *Bot) physicsTick() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.physicsTickLocked()
}

func (b *Bot) physicsTickLocked() {
	b.World.mu.RLock()
	defer b.World.mu.RUnlock()
	b.integrateVerticalLocked()
}

func (b *Bot) integrateVerticalLocked() {
	f := b.World.footingLocked(b.x, b.z, b.y, true)
	ground := f.floor
	if !f.known {
		b.onGround = false
		// 传送和重生时允许区块稍后到达。持续缺块时不能永久冻结在空中，
		// 也不能在未知净空内继续上冲。小步下落，落地仍以碰撞数据或服务端校正为准。
		graceTicks := uint8(4)
		// 出生或重生的首个位置通常先于落脚区段到达。没有初速度时多等几拍，
		// 避免在真实地面尚未到达时先走到地板下面。已知下落不走此分支。
		if b.awaitingSpawnGround && b.vy == 0 {
			graceTicks = 20
		}
		if b.missingFootingTicks < graceTicks {
			b.missingFootingTicks++
			return
		}
		b.awaitingSpawnGround = false
		b.vy = math.Max(-.1, (math.Min(0, b.vy)-.08)*.98)
		b.y += b.vy
		return
	}
	b.missingFootingTicks = 0
	b.awaitingSpawnGround = false
	// 流体不是固体落脚点。保持有限浮升，不能因校正到水下直接抬到水面。
	if f.wet && b.vy <= .12 && b.y <= ground+.06 {
		b.onGround = false
		// 消除水面收敛时的微小上升速度，避免上岸时仍按上升途中处理。
		if math.Abs(ground-b.y) < 1e-5 {
			b.y, b.vy = ground, 0
			return
		}
		b.vy = math.Max(-.12, math.Min(.12, (ground-b.y)*.3))
		if b.vy > 0 {
			b.vy = b.World.sweepLocked(playerBounds(b.x, b.y, b.z), travelY, b.vy)
		}
		b.y += b.vy
		return
	}
	if b.vy > 0 {
		rise := b.World.sweepLocked(playerBounds(b.x, b.y, b.z), travelY, b.vy)
		if rise < b.vy-collisionEpsilon {
			b.y += rise
			b.vy, b.onGround = -.08*.98, false
			return
		}
	}
	if b.vy <= 0 && b.y <= ground+1e-6 {
		b.y, b.vy, b.onGround = ground, 0, true
		return
	}
	// 原版先用本拍速度移动，随后施加重力和阻力，第一拍跳跃高度为 0.42。
	b.y += b.vy
	if f.wet && b.y < ground && b.vy < 0 {
		b.y, b.vy, b.onGround = ground, 0, false
		return
	}
	if !f.wet && b.y <= ground && b.vy <= 0 {
		b.y, b.vy, b.onGround = ground, 0, true
		return
	}
	b.onGround = false
	b.vy = math.Max((b.vy-0.08)*0.98, -3.92)
}

// SetMoveHz 调整普通移动包频率。物理迭代和落地包保持原版时序。
func (b *Bot) SetMoveHz(hz int) error {
	if hz < 1 || hz > 20 {
		return fmt.Errorf("移动频率应为 1..20")
	}
	b.mu.Lock()
	b.MoveHz = hz
	b.mu.Unlock()
	return nil
}
