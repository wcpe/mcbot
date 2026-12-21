package bot

import (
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

// AttackNearest 攻击追踪表内最近实体。返回目标 id 与是否命中候选。
// 距离校验归服务端（3 格触达），行为层只负责节奏：vanilla 攻速约 2/s。
func (b *Bot) AttackNearest() (int32, bool) {
	if b.Entities == nil {
		return 0, false
	}
	x, y, z := b.Position()
	ent, _, ok := b.Entities.Nearest(x, y, z, -1)
	if !ok {
		return 0, false
	}
	if err := b.Attack(ent.ID); err != nil {
		return 0, false
	}
	_ = b.SwingArm()
	return ent.ID, true
}

// SetCombatHostile 战斗目标偏好怪物（非玩家实体）——人怪混战场合避免互殴。
func (b *Bot) SetCombatHostile(on bool) {
	b.combatHostile.Store(on)
}

// CombatLoop 持续攻击最近实体直到 ctx 终止或断开（攻速 500ms 对齐 vanilla 冷却）。
func (b *Bot) CombatLoop(stop <-chan struct{}) {
	tk := time.NewTicker(500 * time.Millisecond)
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

// AttackNearestNonPlayer 攻击最近非玩家实体——目标缺失时本轮空挥不攻击玩家。
func (b *Bot) AttackNearestNonPlayer() (int32, bool) {
	if b.Entities == nil {
		return 0, false
	}
	x, y, z := b.Position()
	ent, _, ok := b.Entities.NearestNonPlayer(x, y, z)
	if !ok {
		return 0, false
	}
	if err := b.Attack(ent.ID); err != nil {
		return 0, false
	}
	_ = b.SwingArm()
	return ent.ID, true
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
