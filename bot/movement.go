package bot

import (
	"fmt"
	"github.com/wcpe/mcproto/session"
	"math"
	"time"
)

// 行为只更新目标。位置积分和发包集中到同一 20Hz 循环，传送也持有同一把锁。
type movementGoal struct {
	x, z, speed, radius float64
	until               time.Time
	combat              bool
}

func (b *Bot) applyCorrection(c session.PositionCorrection) error {
	b.mu.Lock()
	p := c.Resolve(b.poseLocked(), b.Protocol)
	if !finitePose(p) {
		b.mu.Unlock()
		return fmt.Errorf("服务器校正位置或视角无效")
	}
	if err := b.conn.ConfirmPosition(c.ID, p); err != nil {
		b.mu.Unlock()
		return err
	}
	b.x, b.y, b.z = p.X, p.Y, p.Z
	b.yaw, b.pit = p.Yaw, p.Pitch
	b.vx, b.vy, b.vz = p.DX, p.DY, p.DZ
	b.goal = movementGoal{}
	b.lastSent = p
	b.onGround, b.lastGround, b.lastCollision = false, false, false
	b.pursuitUntil.Store(0)
	b.sincePosition = 0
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
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.canWalkLocked() || math.Abs(x) > 3.2e7 || math.Abs(z) > 3.2e7 || math.IsNaN(x+z+radius) {
		return
	}
	speed := 0.215
	if sprint {
		speed = 0.28
	}
	b.goal = movementGoal{x: x, z: z, radius: math.Max(0, radius), speed: speed, until: time.Now().Add(300 * time.Millisecond)}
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
		if g.speed > 0 && now.Before(g.until) {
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
		nx, nz := b.x+stepX+b.vx, b.z+stepZ+b.vz
		if nx != b.x || nz != b.z {
			rx, rz := b.collideLocked(nx, nz)
			collision = rx != nx || rz != nz
			if collision && b.onGround && inputs&1 != 0 && b.World != nil {
				if h, ok := b.World.support(nx, nz); ok && h-b.y <= 1.25 {
					b.vy = 0.42
					b.onGround = false
					jump = true
				}
			}
			if rx != nx {
				b.vx = 0
			}
			if rz != nz {
				b.vz = 0
			}
			b.x, b.z = rx, rz
		}
		if b.World != nil {
			b.physicsTickLocked()
			if b.physTickCount%100 == 0 {
				b.World.EvictBeyond(int32(floorF(b.x))>>4, int32(floorF(b.z))>>4)
			}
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
	ground, ok := b.World.support(b.x, b.z)
	if !ok {
		// 尚未收到落脚区块时保持最近的服务器坐标。
		b.vy = 0
		return
	}
	if ground > b.y+1.25 {
		// 高度表只有最上层，洞穴和挑檐中的玩家不能被抬到屋顶。
		b.vy = 0
		return
	}
	if b.vy <= 0 && b.y <= ground+1e-6 {
		b.y, b.vy, b.onGround = ground, 0, true
		return
	}
	// 原版先用本拍速度移动，随后施加重力和阻力，第一拍跳跃高度为 0.42。
	b.y += b.vy
	if b.y <= ground && b.vy <= 0 {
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
