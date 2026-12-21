package bot

import (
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
	return b.conn.SendPlay("entity_action", map[string]any{
		"entityId":  int64(b.OwnEntityID()),
		"actionId":  action,
		"jumpBoost": int64(0),
	})
}

// OwnEntityID 自身实体 id（join game 捕获；未捕获为 0——0 不是合法实体 id，
// 调用方据此可判未就绪）。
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
	return b.conn.Respawn()
}

// AttackNearest 攻击追踪表内最近实体（玩家互殴与通用模式共用）。
// 射程外追击步进、射程内朝向锁定出刀——与 hostile 变体同一核心，
// 避免超射程空挥垃圾包与原地挂机两种失真。
func (b *Bot) AttackNearest() (int32, bool) {
	if b.Entities == nil {
		return 0, false
	}
	x, y, z := b.Position()
	ent, distSq, ok := b.Entities.Nearest(x, y, z, -1)
	if !ok {
		return 0, false
	}
	return b.pursueOrStrike(ent.ID, ent.X, ent.Z, x, y, z, math.Sqrt(distSq))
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

// pursueOrStrike 追击/出刀共享核心：射程（3.2m vanilla 近战触达）外按
// 冲刺速度 100ms 行程步进并刷新追击窗口（移动写入权仲裁依据）；
// 射程内朝向锁定+出刀（受攻速冷却门控）。
func (b *Bot) pursueOrStrike(entID int32, ex, ez, x, y, z, dist float64) (int32, bool) {
	if dist > 3.2 {
		dx, dz := ex-x, ez-z
		d := dist
		if d < 1e-6 {
			return 0, false
		}
		// 步进对齐冲刺速度 100ms 行程（0.56m/拍）——大步长瞬移在服务端
		// 是 moved-too-quickly 橡皮筋误判源，且视觉上是抽动而非奔跑。
		step := 0.56
		if d-3.0 < step {
			step = d - 3.0
		}
		if step <= 0 {
			step = 0.05
		}
		nx, nz := x+dx/d*step, z+dz/d*step
		nx, nz = b.CollideHorizontal(nx, nz)
		// 追击受阻跳跃——撞墙罚站的人怪大战视觉上就是挂机。
		if nx == x && nz == z {
			b.Jump()
		}
		yaw := float32(math.Atan2(dx, dz) * -180.0 / math.Pi)
		_ = b.SendPositionLook(nx, y, nz, yaw, 0)
		// 追击窗口 260ms：游走循环在此窗口内让位移动写入权。
		b.pursuitUntil.Store(time.Now().Add(260 * time.Millisecond).UnixNano())
		return entID, false
	}
	yaw := float32(math.Atan2(ex-x, ez-z) * -180.0 / math.Pi)
	_ = b.SendPositionLook(x, y, z, yaw, 0)
	// vanilla 攻速冷却：出刀间隔 ≥450ms，过快空挥服务器直接丢弃。
	now := time.Now().UnixNano()
	if now-b.lastAttack.Load() < 450*int64(time.Millisecond) {
		return entID, false
	}
	if err := b.Attack(entID); err != nil {
		return 0, false
	}
	b.lastAttack.Store(now)
	_ = b.SwingArm()
	return entID, true
}

// AttackNearestNonPlayer 攻击最近非玩家实体——目标缺失时本轮空挥不攻击玩家。
func (b *Bot) AttackNearestNonPlayer() (int32, bool) {
	if b.Entities == nil {
		return 0, false
	}
	x, y, z := b.Position()
	ent, distSq, ok := b.Entities.NearestNonPlayer(x, y, z)
	if !ok {
		return 0, false
	}
	// 追踪器返回平方距离（免开方热路径惯例）——消费侧还原线性值。
	return b.pursueOrStrike(ent.ID, ent.X, ent.Z, x, y, z, math.Sqrt(distSq))
}

// DigUntilBreak 挖掘至破坏：start→按硬度等待→finish 的 vanilla 三段式。
// digTimeMs 由调用方按方块硬度给出（无工具泥土约 750ms、草方块约 900ms、
// 沙子约 750ms；瞬破类传 0——服务端接受立即 finish）。
func (b *Bot) DigUntilBreak(x, y, z int32, face int8, digTimeMs int) error {
	if err := b.conn.Dig(session.DigStart, x, y, z, face, b.nextSeq()); err != nil {
		return err
	}
	if digTimeMs > 0 {
		select {
		case <-time.After(time.Duration(digTimeMs) * time.Millisecond):
		case <-b.Done():
			return nil
		}
	}
	return b.conn.Dig(session.DigFinish, x, y, z, face, b.nextSeq())
}
