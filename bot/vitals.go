package bot

import (
	"context"
	"math"
	"time"

	"github.com/wcpe/mcproto/session"
)

// 战斗/生存行为层：攻击循环、挖掘至破坏、重生、冲刺标记、
// 自身实体 id 与生命感知。全部基于服务端权威状态的 vanilla 语义。

// SetSprinting 冲刺标记（entity_action start/stop sprinting——
// 服务端据此刻疾跑视距与粒子，仅移动包不构成拟真冲刺）。
func (b *Bot) SetSprinting(on bool) error {
	action := "start_sprinting"
	if !on {
		action = "stop_sprinting"
	}
	return b.conn.EntityAction(b.OwnEntityID(), action)
}

// OwnEntityID 返回加入世界包中的自身实体编号。旧服可分配零，是否就绪用 HasOwnEntityID 判断。
func (b *Bot) OwnEntityID() int32 {
	return int32(b.ownEntityID.Load())
}

// Health 最近一次服务端同步的生命值（update_health 解码；0=未同步或死亡）。
func (b *Bot) Health() float32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.health
}

// Respawn 死亡重生请求——服务端在玩家死亡后等待 client_command 才重生。
func (b *Bot) Respawn() error {
	b.mu.Lock()
	b.respawnPending = b.healthKnown && b.health <= 0
	b.mu.Unlock()
	if err := b.conn.Respawn(); err != nil {
		b.mu.Lock()
		b.respawnPending = false
		b.mu.Unlock()
		return err
	}
	return nil
}

// AttackNearest 选择最近的活体，追击与近战均由同一移动循环纵向积分。
func (b *Bot) AttackNearest() (int32, bool) { return b.attackNearest(false) }

func (b *Bot) attackNearest(hostile bool) (int32, bool) {
	if b.Entities == nil {
		return 0, false
	}
	x, y, z := b.Position()
	ent, _, ok := b.Entities.NearestTarget(x, y, z, b.OwnEntityID(), hostile)
	if !ok {
		return 0, false
	}
	return ent.ID, b.Engage(ent.ID, true)
}

// SetCombatHostile 战斗目标偏好怪物（非玩家实体）——人怪混战场合避免互殴。
func (b *Bot) SetCombatHostile(on bool) {
	b.combatHostile.Store(on)
}

// CombatLoop 持续攻击最近实体直到 ctx 终止或断开。
// 100ms 拍驱动追击步进（冲刺速度平滑移动），出刀受 vanilla 攻速冷却
// 500ms 门控——追击移动与攻击节奏解耦，避免大步长瞬移式抖动。
func (b *Bot) CombatLoop(stop <-chan struct{}) {
	tk := time.NewTicker(100 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case <-b.Done():
			return
		case <-tk.C:
			if b.combatHostile.Load() {
				b.AttackNearestNonPlayer()
			} else {
				b.AttackNearest()
			}
		}
	}
}

// Engage 在单一移动锁内复核目标和距离，返回本拍是否发出了攻击。
// 射程内也保持短期占用，避免等待攻击冷却时被游走带离。
func (b *Bot) Engage(id int32, chase bool) bool {
	if b.Entities == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.motionReady || b.healthKnown && b.health <= 0 {
		return false
	}
	e, ok := b.Entities.Get(id)
	if !ok || !e.Attackable(b.OwnEntityID()) {
		return false
	}
	dx, dy, dz := e.X-b.x, e.Y-b.y, e.Z-b.z
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist > 3 && !chase {
		return false
	}
	now := time.Now()
	until := now.Add(260 * time.Millisecond)
	b.pursuitUntil.Store(until.UnixNano())
	b.goal = movementGoal{combat: true, until: until}
	if dist > 3 {
		b.goal.x, b.goal.z, b.goal.speed, b.goal.radius = e.X, e.Z, 0.28, 2.45
		return false
	}
	if now.UnixNano()-b.lastAttack.Load() < 450*int64(time.Millisecond) {
		return false
	}
	yaw := float32(-math.Atan2(dx, dz) * 180 / math.Pi)
	pitch := float32(-math.Atan2(dy-0.45, math.Hypot(dx, dz)) * 180 / math.Pi)
	if err := b.setPoseLocked(b.x, b.y, b.z, yaw, pitch, false, true); err != nil {
		return false
	}
	if err := b.conn.Attack(id, false); err != nil {
		return false
	}
	b.lastAttack.Store(now.UnixNano())
	return b.SwingArm() == nil
}

// AttackNow 按动作层给定间隔立即攻击目标，绕过旧行为 450ms 攻速冷却。
// 仅复核实体存活、可攻击与自身动作状态；攻击节奏由调用方负责。
func (b *Bot) AttackNow(id int32) bool {
	if b.Entities == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.motionReady || b.healthKnown && b.health <= 0 {
		return false
	}
	entity, ok := b.Entities.Get(id)
	if !ok || !entity.Attackable(b.OwnEntityID()) {
		return false
	}
	dx, dy, dz := entity.X-b.x, entity.Y-b.y, entity.Z-b.z
	yaw := float32(-math.Atan2(dx, dz) * 180 / math.Pi)
	pitch := float32(-math.Atan2(dy-0.45, math.Hypot(dx, dz)) * 180 / math.Pi)
	if err := b.setPoseLocked(b.x, b.y, b.z, yaw, pitch, false, true); err != nil {
		return false
	}
	if err := b.conn.Attack(id, false); err != nil {
		return false
	}
	b.lastAttack.Store(time.Now().UnixNano())
	return b.SwingArm() == nil
}

// AttackNearestNonPlayer 仅追击原版怪物，找不到时保持不攻击。
func (b *Bot) AttackNearestNonPlayer() (int32, bool) { return b.attackNearest(true) }

// DigUntilBreak 挖掘至破坏：start→按硬度等待→finish 的 vanilla 三段式。
// digTimeMs 由调用方按方块硬度给出（无工具泥土约 750ms、草方块约 900ms、
// 沙子约 750ms；瞬破类传 0——服务端接受立即 finish）。
func (b *Bot) DigUntilBreak(x, y, z int32, face int8, digTimeMs int) error {
	return b.DigContext(context.Background(), x, y, z, face, time.Duration(digTimeMs)*time.Millisecond)
}

// DigContext 在取消时发送取消挖掘，避免已经停止的行为继续破坏方块。
func (b *Bot) DigContext(ctx context.Context, x, y, z int32, face int8, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.conn.Dig(session.DigStart, x, y, z, face, b.nextSeq()); err != nil {
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		_ = b.conn.Dig(session.DigCancel, x, y, z, face, b.nextSeq())
		return ctx.Err()
	case <-b.Done():
		return session.ErrConnClosed
	case <-timer.C:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.conn.Dig(session.DigFinish, x, y, z, face, b.nextSeq())
}

// HasOwnEntityID 表示已读到加入世界包。早期原版服可合法地分配编号零。
func (b *Bot) HasOwnEntityID() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ownEntityKnown
}
