package bot

import (
	"encoding/binary"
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
	if name == "window_items" || name == "set_slot" {
		// 物品组件可能很大，只读窗口号和状态号前缀即可确认最近一次同步版本。
		if len(body) < 2 {
			return
		}
		id, n := int(int8(body[0])), 1
		if b.Protocol >= 768 {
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
		if b.Inventory != nil {
			if packet, ok, err := b.conn.DecodeClientbound(name, body); err == nil && ok {
				b.Inventory.Apply(name, packet)
			}
		}
		return
	}
	m, ok, _ := b.conn.DecodeClientbound(name, body)
	if !ok || m == nil {
		return
	}
	b.mu.Lock()
	changed := false
	switch name {
	case "login", "respawn":
		if id, ok := intOf(m["entityId"]); ok {
			b.ownEntityID.Store(int32(id))
		}
		world, _ := m["worldName"].(string)
		if info, ok := m["worldState"].(map[string]any); ok {
			world, _ = info["name"].(string)
		}
		b.dimension = world
		b.dimensionKnown = world != ""
		b.waitingLoad = b.Protocol >= 769
		b.stateSeq++
		changed = true
	case "update_health":
		if hp, ok := floatOf(m["health"]); ok {
			b.health = hp
			b.healthKnown = true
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
	if changed && b.OnStateChange != nil {
		b.OnStateChange(b.State())
	}
}

func (b *Bot) resetWorld() {
	b.mu.Lock()
	b.motionReady = false
	b.goal = movementGoal{}
	b.vx, b.vy, b.vz = 0, 0, 0
	b.windowID, b.windowState = 0, 0
	b.sprinting = false
	b.healthKnown = false
	b.foodKnown = false
	b.stateSeq++
	b.pursuitUntil.Store(0)
	b.lastAttack.Store(0)
	if b.Entities != nil {
		b.Entities.Reset()
	}
	if b.World != nil {
		b.World.reset()
	}
	b.mu.Unlock()
}

func (b *Bot) blockChanged(x, y, z int32, state int64) {
	if b.World != nil {
		b.World.blockChange(x, y, z, state != 0)
	}
	b.mu.Lock()
	b.blockSeq++
	b.mu.Unlock()
	if b.OnBlockChange != nil {
		b.OnBlockChange(x, y, z, state)
	}
}

// applyBlockChange 解码 block_change 包体：打包 position 后接方块状态 varint。
func (b *Bot) applyBlockChange(body []byte) {
	if len(body) < 9 {
		return
	}
	packed := int64(binary.BigEndian.Uint64(body[0:8]))
	px := int32(packed >> 38)
	py := int32(packed << 52 >> 52)
	pz := int32(packed << 26 >> 38)
	state, n := readVarintBytes(body[8:])
	if n == 0 {
		return
	}
	b.blockChanged(px, py, pz, int64(state))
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
	if b.Protocol >= 764 {
		cx, cz = second, first
	}
	b.World.ForgetChunk(cx, cz)
}

func (b *Bot) multiBlockChange(body []byte) {
	if len(body) < 9 {
		return
	}
	key := int64(binary.BigEndian.Uint64(body))
	// SectionPos 三段都是 section 坐标，换算到方块坐标时三轴都要 ×16。
	x, y, z := int32(key>>42)*16, int32(key<<44>>44)*16, int32(key<<22>>42)*16
	count, n := readVarintBytes(body[8:])
	if n == 0 || count > 4096 {
		return
	}
	rest := body[8+n:]
	for i := 0; i < count; i++ {
		v, n := readVarintBytes(rest)
		if n == 0 {
			return
		}
		rest = rest[n:]
		b.blockChanged(x+int32(v>>8&15), y+int32(v&15), z+int32(v>>4&15), int64(v>>12))
	}
}

func (b *Bot) applyVelocity(body []byte) {
	id, n := readVarintBytes(body)
	if n == 0 || int32(id) != b.OwnEntityID() {
		return
	}
	var x, y, z float64
	if b.Protocol < 773 {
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
