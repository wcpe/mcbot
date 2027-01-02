package bot

import (
	"encoding/binary"
	"time"

	"github.com/wcpe/mcbot/bot/internal/terrain"
	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/session"
)

// State 是同一时刻的坐标与服务端最近同步的生命、饥饿、维度及窗口。
type State struct {
	X, Y, Z                     float64
	Yaw, Pitch                  float32
	PositionKnown               bool
	Ready                       bool
	Health                      float32
	HealthKnown                 bool
	Food                        int
	FoodKnown                   bool
	Dimension                   string
	DimensionKnown              bool
	WorldSeq, BlockSeq, PoseSeq uint64
	StateSeq                    uint64
	SpawnRound                  uint64
	OnGround                    bool
	OnGroundKnown               bool
	Window                      int
}

// State 以一次加锁读取所有字段，避免观察到跨传送拼接的坐标。
func (b *Bot) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return State{
		X: b.x, Y: b.y, Z: b.z, Yaw: b.yaw, Pitch: b.pit,
		PositionKnown: b.motionReady, Ready: b.motionReady,
		Health: b.health, HealthKnown: b.healthKnown,
		Food: b.food, FoodKnown: b.foodKnown,
		Dimension: b.dimension, DimensionKnown: b.dimensionKnown,
		WorldSeq: b.worldSeq, BlockSeq: b.blockSeq, PoseSeq: b.poseSeq,
		StateSeq: b.stateSeq, SpawnRound: uint64(b.spawnSeq.Load()),
		OnGround: b.onGround, OnGroundKnown: b.motionReady, Window: b.windowID,
	}
}

func (b *Bot) observeState(name string, body []byte) {
	if name == "explosion" {
		b.observeTerrainExplosion(body)
		return
	}
	if name == "window_items" || name == "set_slot" {
		if b.Inventory != nil {
			b.observeInventory(name, body)
			return
		}
		// 物品组件可能很大，只读窗口号和状态号前缀即可确认最近一次同步版本。
		if !profile.For(b.Protocol).StateID || len(body) < 2 {
			return
		}
		id, n := int(int8(body[0])), 1
		if profile.For(b.Protocol).WideContainerID {
			id, n = readVarintBytes(body)
		}
		if n == 0 {
			return
		}
		state, m := readVarintBytes(body[n:])
		b.mu.Lock()
		if m > 0 && id == b.windowID {
			b.windowState = int32(state)
		}
		b.mu.Unlock()
		return
	}
	// 能力包的完整布局为一个标志字节和两个浮点数。宽容解码的部分值不能覆盖旧状态。
	if name == "abilities" && len(body) != 9 {
		return
	}
	m, ok, decodeErr := b.conn.DecodeClientbound(name, body)
	if name == "abilities" && decodeErr != nil {
		return
	}
	if !ok || m == nil {
		if name == "respawn" || name == "login" && b.State().Ready {
			b.resetWorld()
			b.worldInvalidated(name)
			if b.OnStateChange != nil {
				b.OnStateChange(b.State())
			}
		}
		return
	}
	b.mu.Lock()
	changed := false
	resetReason := ""
	switch name {
	case "update_time":
		if age, ok := intOf(m["age"]); ok {
			b.wanderClock.observe(age, time.Now())
			b.waitingForProgress.Store(false)
		}
	case "login", "respawn":
		world, _ := m["worldName"].(string)
		seed, known := intOf(m["hashedSeed"])
		if info, ok := m["worldState"].(map[string]any); ok {
			world, _ = info["name"].(string)
			seed, known = intOf(info["hashedSeed"])
		}
		if world == "" {
			if id, ok := intOf(m["dimension"]); ok {
				switch id {
				case -1:
					world = "minecraft:the_nether"
				case 0:
					world = "minecraft:overworld"
				case 1:
					world = "minecraft:the_end"
				}
			} else {
				world, _ = m["dimension"].(string)
			}
		}
		if name == "login" && b.motionReady {
			b.resetWorldLocked(false)
			resetReason = "transfer"
		}
		if name == "respawn" {
			resetReason = "respawn"
			// 同世界死亡重生不保证重发仍在视距内的区块。转服、重配或身份不明时绝不沿用。
			keep := b.respawnPending && b.healthKnown && b.health <= 0 && world != "" && world == b.dimension && known && b.worldSeedKnown && seed == b.worldSeed
			b.resetWorldLocked(keep)
			if keep {
				resetReason = "death"
			}
		}
		if id, ok := intOf(m["entityId"]); ok {
			b.ownEntityKnown = true
			b.ownEntityID.Store(int32(id))
		}
		b.dimension = world
		b.worldSeed, b.worldSeedKnown = seed, known
		b.dimensionKnown = world != ""
		b.waitingLoad = profile.For(b.Protocol).PlayerLoaded
		b.stateSeq++
		changed = true
	case "update_health":
		if hp, ok := floatOf(m["health"]); ok {
			b.health = hp
			b.healthKnown = true
			if hp > 0 {
				b.respawnPending = false
			}
			changed = true
		}
		if n, ok := intOf(m["food"]); ok {
			b.food = int(n)
			b.foodKnown = true
			changed = true
		}
	case "abilities":
		if flags, ok := intOf(m["flags"]); ok {
			b.abilitiesFlags = int8(flags)
			b.abilitiesKnown = true
		}
		if speed, ok := floatOf(m["flyingSpeed"]); ok {
			b.flyingSpeed = speed
		}
		if speed, ok := floatOf(m["walkingSpeed"]); ok {
			b.walkingSpeed = speed
		}
	}
	b.mu.Unlock()
	if name == "login" || name == "respawn" {
		b.invalidateWindows()
	}
	if resetReason != "" {
		b.worldInvalidated(resetReason)
	}
	if changed && b.OnStateChange != nil {
		b.OnStateChange(b.State())
	}
}

func (b *Bot) resetWorld() {
	b.mu.Lock()
	b.resetWorldLocked(false)
	b.ownEntityKnown = false
	b.ownEntityID.Store(0)
	b.mu.Unlock()
	b.invalidateWindows()
}

func (b *Bot) resetWorldLocked(keepTerrain bool) {
	b.wanderClock = wanderClock{}
	b.wanderLandedAt = time.Time{}
	b.waitingForProgress.Store(false)
	b.worldSeedKnown, b.respawnPending = false, false
	b.dimension, b.dimensionKnown = "", false
	b.motionReady = false
	b.missingFootingTicks = 0
	b.awaitingSpawnGround = false
	b.jumpQueued, b.onGround = false, false
	// 新后端没有收到上一世界的按键状态，首个同向输入必须重新发送。
	b.input = 0
	b.goal = movementGoal{}
	b.vx, b.vy, b.vz = 0, 0, 0
	b.windowID, b.windowState, b.transactionID = 0, 0, 0
	b.abilitiesFlags, b.abilitiesKnown = 0, false
	b.flyingSpeed, b.walkingSpeed = 0, 0
	b.x, b.y, b.z, b.yaw, b.pit = 0, 0, 0, 0, 0
	b.sprinting = false
	b.healthKnown = false
	b.foodKnown = false
	b.stateSeq++
	b.pursuitUntil.Store(0)
	b.lastAttack.Store(0)
	if b.Entities != nil {
		if keepTerrain {
			b.Entities.Reset()
		} else {
			b.Entities.ResetConnection()
		}
	}
	if b.World != nil && !keepTerrain {
		b.World.reset()
	}
}

type terrainUpdate struct {
	x, y, z int32
	state   int64
}

func (b *Bot) blockChanged(x, y, z int32, state int64) {
	b.applyTerrainUpdates([]terrainUpdate{{x, y, z, state}}, 0, 0, 0)
}

// 同一服务端事件中地形和速度必须一起生效。锁顺序始终是 Bot → World，用户回调在锁外。
func (b *Bot) applyTerrainUpdates(updates []terrainUpdate, dx, dy, dz float64) {
	b.mu.Lock()
	if w := b.World; w != nil && len(updates) > 0 {
		table := terrain.Heights(b.Protocol)
		w.mu.Lock()
		for _, v := range updates {
			shape := uint16(16)
			if v.state == 0 {
				shape = 0
			} else if v.state > 0 && v.state < int64(len(table)) {
				shape = table[v.state]
			}
			w.changeLocked(v.x, v.y, v.z, shape)
		}
		w.mu.Unlock()
	}
	b.blockSeq += uint64(len(updates))
	// 爆炸提供冲量，需要与已有速度相加。普通方块更新不改动速度或落地位。
	if (dx != 0 || dy != 0 || dz != 0) && b.motionReady && (!b.healthKnown || b.health > 0) {
		b.vx += dx
		b.vy += dy
		b.vz += dz
		if b.vy > 0 {
			b.onGround = false
		}
	}
	cb := b.OnBlockChange
	b.mu.Unlock()
	if cb != nil {
		for _, v := range updates {
			cb(v.x, v.y, v.z, v.state)
		}
	}
}

// applyBlockChange 解码 block_change 包体：打包 position 后接方块状态 varint。
func (b *Bot) applyBlockChange(body []byte) {
	x, y, z, state, err := session.DecodeBlockChange(body, b.Protocol)
	if err == nil {
		b.blockChanged(x, y, z, state)
	}
}

// unloadChunk 按协议版本解码 unload_chunk 的 chunk 坐标并移除高度表。
// 763 字段顺序为 chunkX/chunkZ，764+ 交换为 chunkZ/chunkX。
func (b *Bot) unloadChunk(body []byte) {
	if b.World == nil || len(body) < 8 {
		return
	}
	first := int32(binary.BigEndian.Uint32(body[0:4]))
	second := int32(binary.BigEndian.Uint32(body[4:8]))
	cx, cz := first, second
	if profile.For(b.Protocol).UnloadZFirst {
		cx, cz = second, first
	}
	b.World.ForgetChunk(cx, cz)
}

func (b *Bot) multiBlockChange(body []byte) {
	var updates []terrainUpdate
	if err := session.DecodeBlockChanges(body, b.Protocol, func(x, y, z int32, state int64) { updates = append(updates, terrainUpdate{x, y, z, state}) }); err == nil && len(updates) > 0 {
		b.applyTerrainUpdates(updates, 0, 0, 0)
	}
}

func (b *Bot) applyVelocity(body []byte) {
	id, n := readVarintBytes(body)
	if profile.For(b.Protocol).IntEntityID {
		if len(body) < 4 {
			return
		}
		id, n = int(binary.BigEndian.Uint32(body)), 4
	}
	if n == 0 || int32(id) != b.OwnEntityID() {
		return
	}
	var x, y, z float64
	if !profile.For(b.Protocol).PackedVelocity {
		if len(body) != n+6 {
			return
		}
		value := func(off int) float64 { return float64(int16(binary.BigEndian.Uint16(body[n+off:]))) / 8000 }
		x, y, z = value(0), value(2), value(4)
	} else {
		m, ok, err := b.conn.DecodeClientbound("entity_velocity", body)
		if !ok || err != nil {
			return
		}
		vec, ok := m["velocity"].(map[string]any)
		if !ok {
			return
		}
		x, _ = vec["x"].(float64)
		y, _ = vec["y"].(float64)
		z, _ = vec["z"].(float64)
	}
	b.mu.Lock()
	b.vx, b.vy, b.vz = x, y, z
	if y > 0 {
		b.onGround = false
	}
	b.mu.Unlock()
}

func (b *Bot) poseLocked() session.PlayerPose {
	return session.PlayerPose{X: b.x, Y: b.y, Z: b.z, Yaw: b.yaw, Pitch: b.pit, DX: b.vx, DY: b.vy, DZ: b.vz}
}
