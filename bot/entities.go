package bot

import (
	"sync"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/session"
)

// 实体追踪理解层：bot 对周围世界的最小感知。
// 设计取舍：只缓存 id/类型/位置/视角/生命值——战斗压测的靶向与避障输入；
// 其余 metadata/装备/属性不缓存，避免为压测行为无关的数据付出全量解析成本。

// Entity 一个被追踪实体。
type Entity struct {
	ID          int32
	Type        int32 // spawn_entity 的类型 id（玩家为 -1 标记）
	X, Y, Z     float64
	DX, DY, DZ  float64
	Yaw         float32
	Pitch       float32
	OnGround    bool
	IsPlayer    bool
	UUID        [16]byte
	Name        string
	TypeName    string
	Kind        data.EntityKind
	Spectator   bool
	Dead        bool
	Health      float32
	HealthKnown bool
	// HurtCount 累计观测到的受击动画次数（hurt_animation）。
	// 玩家目标的真实生命值不经 metadata 下发，受击动画是客户端侧
	// 唯一可信的"伤害已生效"证据，供场景断言与压测观测使用。
	HurtCount int
}

// EntityTracker 实体表。并发安全。
type EntityTracker struct {
	mu           sync.RWMutex
	entities     map[int32]*Entity
	protocol     int32
	players      map[[16]byte]session.PlayerEntry
	playerTypeID int32 // 本版本玩家实体类型注册表 id（1.20.2+ spawn_entity 判别）
}

// NewEntityTracker 建空表。
func NewEntityTracker() *EntityTracker {
	return NewEntityTrackerForVersion(0)
}

// NewEntityTrackerForVersion 版本感知构造：协议号决定玩家实体类型 id。
// 1.20.2+ 玩家经 spawn_entity 生成，类型 id 逐版本漂移，
// 数据源 mcproto data.PlayerTypeID（minecraft-data 逐版本实查）。
func NewEntityTrackerForVersion(protocol int32) *EntityTracker {
	t := &EntityTracker{entities: map[int32]*Entity{}, protocol: protocol, players: make(map[[16]byte]session.PlayerEntry), playerTypeID: data.PlayerTypeID(protocol)}
	return t
}

// Get 查实体。
func (t *EntityTracker) Get(id int32) (*Entity, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	e, ok := t.entities[id]
	if !ok {
		return nil, false
	}
	cp := *e
	return &cp, true
}

// Count 当前追踪数。
func (t *EntityTracker) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.entities)
}

// Range 遍历快照（回调内不得再调 tracker 方法——持读锁）。
func (t *EntityTracker) Range(fn func(*Entity)) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, e := range t.entities {
		fn(e)
	}
}

// Nearest 找最近实体（typeFilter<0 不过滤）。
func (t *EntityTracker) Nearest(x, y, z float64, typeFilter int32) (*Entity, float64, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var best *Entity
	bestD := 1e18
	for _, e := range t.entities {
		if typeFilter >= 0 && e.Type != typeFilter {
			continue
		}
		dx, dy, dz := e.X-x, e.Y-y, e.Z-z
		d := dx*dx + dy*dy + dz*dz
		if d < bestD {
			bestD = d
			best = e
		}
	}
	if best == nil {
		return nil, 0, false
	}
	cp := *best
	return &cp, bestD, true
}

// Reset 清空追踪表——respawn（维度切换/死亡重生）后旧实体全部失效，
// 留存即成幻影：攻击幻影 id 必触发服务端 invalid entity 踢出。
func (t *EntityTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entities = make(map[int32]*Entity)
}

// NearestNonPlayer 只选择已知怪物，排除掉落物、装饰实体与弹射物。
func (t *EntityTracker) NearestNonPlayer(x, y, z float64) (*Entity, float64, bool) {
	return t.NearestTarget(x, y, z, 0, true)
}

// Attackable 只有明确识别的活体可以成为自动攻击目标。
func (e Entity) Attackable(self int32) bool {
	return e.ID != self && !e.Dead && !e.Spectator && (e.IsPlayer || e.Kind == data.EntityMob || e.Kind == data.EntityHostile)
}

// Hostile 表示注册表中的怪物类型。
func (e Entity) Hostile() bool { return e.Kind == data.EntityHostile }

// NearestTarget 按距离和实体编号稳定选择可攻击目标。
func (t *EntityTracker) NearestTarget(x, y, z float64, self int32, hostile bool) (*Entity, float64, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var best *Entity
	var distance float64
	for _, e := range t.entities {
		if !e.Attackable(self) || hostile && !e.Hostile() {
			continue
		}
		dx, dy, dz := e.X-x, e.Y-y, e.Z-z
		d := dx*dx + dy*dy + dz*dz
		if best == nil || d < distance || d == distance && e.ID < best.ID {
			best = e
			distance = d
		}
	}
	if best == nil {
		return nil, 0, false
	}
	cp := *best
	return &cp, distance, true
}

func (t *EntityTracker) updatePlayers(entries []session.PlayerEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, entry := range entries {
		old := t.players[entry.UUID]
		if entry.Name == "" {
			entry.Name = old.Name
		}
		if !entry.HasGameMode {
			entry.GameMode = old.GameMode
			entry.HasGameMode = old.HasGameMode
		}
		t.players[entry.UUID] = entry
	}
	for _, e := range t.entities {
		if e.IsPlayer {
			t.linkPlayer(e)
		}
	}
}

func (t *EntityTracker) linkPlayer(e *Entity) {
	e.Kind, e.TypeName = data.EntityPlayer, "player"
	if profile, ok := t.players[e.UUID]; ok {
		e.Name = profile.Name
		e.Spectator = profile.GameMode == 3
	}
}

func numberValue(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int8:
		return float64(n)
	case uint8:
		return float64(n)
	case int16:
		return float64(n)
	case uint16:
		return float64(n)
	case int32:
		return float64(n)
	case uint32:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}

func decodeByteAngle(v int8) float32 {
	return float32(v) * (360.0 / 256.0)
}

func byteAngleValue(v any) float32 {
	return decodeByteAngle(int8(numberValue(v)))
}

// applyVelocity 按版本量化单位保存实体速度：768-772 为 i16/8000，773+ 为 lpVec3。
func (t *EntityTracker) applyVelocity(e *Entity, raw any) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	scale := 1.0
	if t.protocol < 773 {
		scale = 1.0 / 8000.0
	}
	e.DX = numberValue(m["x"]) * scale
	e.DY = numberValue(m["y"]) * scale
	e.DZ = numberValue(m["z"]) * scale
}

// 1.20-1.21 原版 Entity 占 metadata 0-7，LivingEntity 的 DATA_HEALTH_ID 固定为 9。
const entityMetadataHealthKey = 9

// applyMetadata 从实体元数据条目中提取生命值；其他字段按最小感知原则忽略。
func applyMetadata(e *Entity, raw any) {
	entries, ok := raw.([]any)
	if !ok {
		return
	}
	for _, item := range entries {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		key, ok := entry["key"]
		if !ok || int(numberValue(key)) != entityMetadataHealthKey {
			continue
		}
		if typ, _ := entry["type"].(string); typ != "float" {
			continue
		}
		value, ok := entry["value"]
		if !ok {
			continue
		}
		switch value.(type) {
		case float32, float64:
		default:
			continue
		}
		health := float32(numberValue(value))
		e.Health = health
		e.HealthKnown = true
		if health <= 0 {
			e.Dead = true
		}
		return
	}
}

// 相对位移编码单位：1/4096 方块（wiki.vg 常量）。
const relMoveUnit = 1.0 / 4096.0

// handlePacket 按包名+解码值更新实体表。返回值表示是否识别。
func (t *EntityTracker) handlePacket(name string, vals map[string]any) bool {
	num := func(key string) float64 { return numberValue(vals[key]) }
	id := func() int32 {
		switch v := vals["entityId"].(type) {
		case int32:
			return v
		case int64:
			return int32(v)
		case float64:
			return int32(v)
		}
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch name {
	case "spawn_entity":
		if _, ok := vals["type"]; !ok || vals["z"] == nil {
			return false
		}
		typ := int32(num("type"))
		e := &Entity{
			ID:   id(),
			Type: typ,
			X:    num("x"), Y: num("y"), Z: num("z"),
			Yaw: byteAngleValue(vals["yaw"]), Pitch: byteAngleValue(vals["pitch"]),
			// 1.20.2+ 玩家经本包生成：类型 id 命中版本玩家注册表 id 即玩家
			IsPlayer: t.playerTypeID > 0 && typ == t.playerTypeID,
		}
		t.applyVelocity(e, vals["velocity"])
		e.UUID, _ = vals["objectUUID"].([16]byte)
		if meta, ok := data.LookupEntity(t.protocol, typ); ok {
			e.Kind, e.TypeName, e.Name = meta.Kind, meta.Name, meta.Name
		}
		if e.IsPlayer {
			t.linkPlayer(e)
		}
		t.entities[e.ID] = e
		return true
	case "named_entity_spawn":
		e := &Entity{
			ID:       id(),
			Type:     -1,
			IsPlayer: true,
			X:        num("x"), Y: num("y"), Z: num("z"),
			Yaw: byteAngleValue(vals["yaw"]), Pitch: byteAngleValue(vals["pitch"]),
		}
		e.UUID, _ = vals["playerUUID"].([16]byte)
		t.linkPlayer(e)
		t.entities[e.ID] = e
		return true
	case "player_remove":
		if ids, ok := vals["players"].([]any); ok {
			for _, key := range ids {
				if uuid, ok := key.([16]byte); ok {
					delete(t.players, uuid)
				}
			}
		}
		return true
	case "entity_status":
		if e := t.entities[id()]; e != nil && num("entityStatus") == 3 {
			e.Dead = true
		}
		return true
	case "hurt_animation":
		if e := t.entities[id()]; e != nil {
			e.HurtCount++
		}
		return true
	case "entity_metadata":
		if e := t.entities[id()]; e != nil {
			applyMetadata(e, vals["metadata"])
		}
		return true
	case "rel_entity_move", "entity_move_look":
		if e, ok := t.entities[id()]; ok {
			e.X += num("dX") * relMoveUnit
			e.Y += num("dY") * relMoveUnit
			e.Z += num("dZ") * relMoveUnit
			if ground, ok := vals["onGround"].(bool); ok {
				e.OnGround = ground
			}
			if name == "entity_move_look" {
				e.Yaw = byteAngleValue(vals["yaw"])
				e.Pitch = byteAngleValue(vals["pitch"])
			}
		}
		return true
	case "entity_look":
		if e, ok := t.entities[id()]; ok {
			e.Yaw = byteAngleValue(vals["yaw"])
			e.Pitch = byteAngleValue(vals["pitch"])
			if ground, ok := vals["onGround"].(bool); ok {
				e.OnGround = ground
			}
		}
		return true
	case "entity_velocity":
		if e := t.entities[id()]; e != nil {
			t.applyVelocity(e, vals["velocity"])
		}
		return true
	case "entity_teleport", "sync_entity_position":
		if e := t.entities[id()]; e != nil && vals["z"] != nil {
			yaw, pitch := float32(num("yaw")), float32(num("pitch"))
			if t.protocol < 768 {
				yaw, pitch = byteAngleValue(vals["yaw"]), byteAngleValue(vals["pitch"])
			}
			previous := session.PlayerPose{
				X: e.X, Y: e.Y, Z: e.Z, Yaw: e.Yaw, Pitch: e.Pitch,
				DX: e.DX, DY: e.DY, DZ: e.DZ,
			}
			c := session.PositionCorrection{
				Flags: uint32(num("flags")),
				PlayerPose: session.PlayerPose{
					X: num("x"), Y: num("y"), Z: num("z"),
					Yaw: yaw, Pitch: pitch,
					DX: num("dx"), DY: num("dy"), DZ: num("dz"),
				},
			}
			p := c.Resolve(previous, t.protocol)
			e.X, e.Y, e.Z = p.X, p.Y, p.Z
			e.Yaw, e.Pitch = p.Yaw, p.Pitch
			e.DX, e.DY, e.DZ = p.DX, p.DY, p.DZ
			if ground, ok := vals["onGround"].(bool); ok {
				e.OnGround = ground
			}
		}
		return true
	case "entity_destroy":
		if ids, ok := vals["entityIds"].([]any); ok {
			for _, raw := range ids {
				switch v := raw.(type) {
				case int32:
					delete(t.entities, v)
				case int64:
					delete(t.entities, int32(v))
				case float64:
					delete(t.entities, int32(v))
				}
			}
		}
		return true
	}
	return false
}

// isEntityPacket 实体系包名判定（追踪覆盖面=位置生命周期核心五族）。
func isEntityPacket(name string) bool {
	switch name {
	case "spawn_entity", "named_entity_spawn", "rel_entity_move",
		"entity_move_look", "entity_look", "entity_teleport", "sync_entity_position", "entity_velocity", "entity_status", "hurt_animation", "entity_metadata", "player_remove", "entity_destroy":
		return true
	}
	return false
}

// stripPacketID 去掉帧首 varint 包 id，返回包体。
func stripPacketID(frame []byte) []byte {
	for i := 0; i < len(frame) && i < 5; i++ {
		if frame[i]&0x80 == 0 {
			return frame[i+1:]
		}
	}
	return nil
}

// handleTyped 类型化快道消费：genproto 生成结构体经族接口取字段直更实体表。
// 零中间 map 分配——拥挤压测场景实体移动包是 server→client 流量主体，
// 解释器路径（359ns/344B 每包）在本族被静态解码（16.6ns/0B）取代。
// 返回 false=类型不含本族接口（形态漂移版本），调用方回退解释器。
func (t *EntityTracker) handleTyped(name string, decoded any) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch name {
	case "rel_entity_move":
		rm, ok := decoded.(interface {
			RelMoveFields() (int32, int16, int16, int16, bool)
		})
		if !ok {
			return false
		}
		id, dx, dy, dz, ground := rm.RelMoveFields()
		if e, hit := t.entities[id]; hit {
			e.X += float64(dx) * relMoveUnit
			e.Y += float64(dy) * relMoveUnit
			e.Z += float64(dz) * relMoveUnit
			e.OnGround = ground
		}
		return true
	case "entity_move_look":
		rm, ok := decoded.(interface {
			RelMoveFields() (int32, int16, int16, int16, bool)
		})
		if !ok {
			return false
		}
		look, ok := decoded.(interface {
			LookFields() (yaw, pitch int8)
		})
		if !ok {
			return false
		}
		id, dx, dy, dz, ground := rm.RelMoveFields()
		yaw, pitch := look.LookFields()
		if e, hit := t.entities[id]; hit {
			e.X += float64(dx) * relMoveUnit
			e.Y += float64(dy) * relMoveUnit
			e.Z += float64(dz) * relMoveUnit
			e.Yaw, e.Pitch = decodeByteAngle(yaw), decodeByteAngle(pitch)
			e.OnGround = ground
		}
		return true
	}
	return false
}
