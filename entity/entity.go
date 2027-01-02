// Package entity 实体追踪理解层：bot 对周围世界的最小感知。
// 设计取舍：只缓存 id/类型/位置/视角/生命值——战斗压测的靶向与避障输入；
// 其余 metadata/装备/属性不缓存，避免为压测行为无关的数据付出全量解析成本。
package entity

import (
	"encoding/hex"
	"strings"
	"sync"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/session"
)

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

// Tracker 实体表。并发安全。
type Tracker struct {
	mu       sync.RWMutex
	entities map[int32]*Entity
	players  map[[16]byte]session.PlayerEntry
	*entityLayout
}

// 同一协议的常量对所有连接只读，避免每个追踪器重复持有整份字段布局。
type entityLayout struct {
	protocol               int32
	features               profile.Features
	positionUnit, moveUnit float64
}

func newEntityLayout(p int32) *entityLayout {
	layout := &entityLayout{protocol: p, features: profile.For(p), positionUnit: 1, moveUnit: relMoveUnit}
	if p != 0 && layout.features.FixedPoint {
		layout.positionUnit, layout.moveUnit = 1.0/32, 1.0/32
	}
	return layout
}

var entityLayouts = func() map[int32]*entityLayout {
	layouts := make(map[int32]*entityLayout, len(data.Versions)+1)
	layouts[0] = newEntityLayout(0)
	for _, p := range data.Versions {
		layouts[p] = newEntityLayout(p)
	}
	return layouts
}()

// NewTracker 建空表。
func NewTracker() *Tracker {
	return NewTrackerForVersion(0)
}

// NewTrackerForVersion 版本感知构造：协议号决定玩家实体类型 id。
// 1.20.2+ 玩家经 spawn_entity 生成，类型 id 逐版本漂移，
// 数据源 mcproto data.PlayerTypeID（minecraft-data 逐版本实查）。
func NewTrackerForVersion(protocol int32) *Tracker {
	t := &Tracker{entities: map[int32]*Entity{}, players: make(map[[16]byte]session.PlayerEntry)}
	t.BindProtocol(protocol)
	return t
}

// BindProtocol 在连接开始前将无参构造的追踪器绑定到实际协议。
// 切换协议时旧实体编号不再适用，必须一起清除。
func (t *Tracker) BindProtocol(p int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entityLayout == nil || t.protocol != p {
		clear(t.entities)
		clear(t.players)
	}
	t.entityLayout = entityLayouts[p]
	if t.entityLayout == nil {
		t.entityLayout = newEntityLayout(p)
	}
}

// Get 查实体。
func (t *Tracker) Get(id int32) (*Entity, bool) {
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
func (t *Tracker) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.entities)
}

// Range 遍历快照（回调内不得再调 tracker 方法——持读锁）。
func (t *Tracker) Range(fn func(*Entity)) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, e := range t.entities {
		fn(e)
	}
}

// Nearest 找最近实体（typeFilter<0 不过滤）。
func (t *Tracker) Nearest(x, y, z float64, typeFilter int32) (*Entity, float64, bool) {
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
func (t *Tracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entities = make(map[int32]*Entity)
}

// ResetConnection 在重新配置或切换后端时同时清空玩家资料，避免复用旧服旁观者状态。
func (t *Tracker) ResetConnection() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.entities)
	clear(t.players)
}

// NearestNonPlayer 只选择已知怪物，排除掉落物、装饰实体与弹射物。
func (t *Tracker) NearestNonPlayer(x, y, z float64) (*Entity, float64, bool) {
	return t.NearestTarget(x, y, z, 0, true)
}

// Attackable 只有明确识别的活体可以成为自动攻击目标。
func (e Entity) Attackable(self int32) bool {
	return e.ID != self && !e.Dead && !e.Spectator && (e.IsPlayer || e.Kind == data.EntityMob || e.Kind == data.EntityHostile)
}

// Hostile 表示注册表中的怪物类型。
func (e Entity) Hostile() bool { return e.Kind == data.EntityHostile }

// NearestTarget 按距离和实体编号稳定选择可攻击目标。
func (t *Tracker) NearestTarget(x, y, z float64, self int32, hostile bool) (*Entity, float64, bool) {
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

// UpdatePlayers 合并 player_info 条目并回填已追踪玩家的名称与观战态。
func (t *Tracker) UpdatePlayers(entries []session.PlayerEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, entry := range entries {
		if t.features.IntEntityID {
			continue
		} // 1.7 没有列表 UUID，玩家名取自生成包。
		if entry.Removed {
			delete(t.players, entry.UUID)
			continue
		}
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

func (t *Tracker) linkPlayer(e *Entity) {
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
	case uint64:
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

func (t *Tracker) moveEntity(e *Entity, m map[string]any) {
	e.X += numberValue(m["dX"]) * t.moveUnit
	e.Y += numberValue(m["dY"]) * t.moveUnit
	e.Z += numberValue(m["dZ"]) * t.moveUnit
}

func (t *Tracker) packetVelocity(e *Entity, vals map[string]any) {
	// 协议 4、5 的物体生成包都把速度放在 objectData 内。
	// 只有协议 4 的生物生成包与独立速度包还使用顶层分量。
	object, nested := vals["objectData"].(map[string]any)
	if t.features.SplitLivingVelocity || (t.features.IntEntityID && nested) {
		if nested {
			vals = object
		}
		e.DX = numberValue(vals["velocityX"]) / 8000
		e.DY = numberValue(vals["velocityY"]) / 8000
		e.DZ = numberValue(vals["velocityZ"]) / 8000
		return
	}
	t.applyVelocity(e, vals["velocity"])
}

// applyVelocity 按版本量化单位保存实体速度，773 以前为 i16/8000，后续为 lpVec3。
func (t *Tracker) applyVelocity(e *Entity, raw any) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	scale := 1.0
	if !t.features.PackedVelocity {
		scale = 1.0 / 8000.0
	}
	e.DX = numberValue(m["x"]) * scale
	e.DY = numberValue(m["y"]) * scale
	e.DZ = numberValue(m["z"]) * scale
}

// applyMetadata 从实体元数据条目中提取生命值；其他字段按最小感知原则忽略。
func (t *Tracker) applyMetadata(e *Entity, raw any) {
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
		if !ok || int(numberValue(key)) != t.features.HealthKey {
			continue
		}
		if typ, _ := entry["type"].(string); typ != "float" && (t.features.NamedMetadata || int(numberValue(entry["type"])) != t.features.HealthFloatType) {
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

// HandlePacket 按包名+解码值更新实体表。返回值表示是否识别。
func (t *Tracker) HandlePacket(name string, vals map[string]any) bool {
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
	case "spawn_entity", "spawn_entity_living":
		if _, ok := vals["type"]; !ok || vals["z"] == nil {
			return false
		}
		typ := int32(num("type"))
		e := &Entity{
			ID:   id(),
			Type: typ,
			X:    num("x") * t.positionUnit, Y: num("y") * t.positionUnit, Z: num("z") * t.positionUnit,
			Yaw: byteAngleValue(vals["yaw"]), Pitch: byteAngleValue(vals["pitch"]),
		}
		t.packetVelocity(e, vals)
		lookup := data.LookupObject
		uuid := "objectUUID"
		if name == "spawn_entity_living" {
			lookup = data.LookupEntity
			uuid = "entityUUID"
		}
		e.UUID, _ = vals[uuid].([16]byte)
		if meta, ok := lookup(t.protocol, typ); ok {
			e.Kind, e.TypeName, e.Name = meta.Kind, meta.Name, meta.Name
			e.IsPlayer = meta.Kind == data.EntityPlayer
		}
		t.applyMetadata(e, vals["metadata"])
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
			X:        num("x") * t.positionUnit, Y: num("y") * t.positionUnit, Z: num("z") * t.positionUnit,
			Yaw: byteAngleValue(vals["yaw"]), Pitch: byteAngleValue(vals["pitch"]),
		}
		e.UUID, _ = vals["playerUUID"].([16]byte)
		if text, ok := vals["playerUUID"].(string); ok {
			if raw, err := hex.DecodeString(strings.ReplaceAll(text, "-", "")); err == nil && len(raw) == 16 {
				copy(e.UUID[:], raw)
			}
		}
		e.Name, _ = vals["playerName"].(string)
		t.applyMetadata(e, vals["metadata"])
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
		if e := t.entities[id()]; e != nil {
			switch num("entityStatus") {
			case 2:
				if !t.features.NamedMetadata {
					e.HurtCount++
				}
			case 3:
				e.Dead = true
			}
		}
		return true
	case "hurt_animation":
		if e := t.entities[id()]; e != nil {
			e.HurtCount++
		}
		return true
	case "entity_metadata":
		if e := t.entities[id()]; e != nil {
			t.applyMetadata(e, vals["metadata"])
		}
		return true
	case "rel_entity_move", "entity_move_look":
		if e, ok := t.entities[id()]; ok {
			motion := vals
			if move, ok := vals["move"].(map[string]any); ok {
				motion = move
				steps, _ := move["steps"].([]any)
				for _, entry := range steps {
					step, _ := entry.(map[string]any)
					t.moveEntity(e, step)
				}
			} else {
				t.moveEntity(e, vals)
			}
			if ground, ok := motion["onGround"].(bool); ok {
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
			t.packetVelocity(e, vals)
		}
		return true
	case "entity_teleport", "sync_entity_position":
		position := vals
		if steps, ok := vals["steps"].([]any); ok && len(steps) > 0 {
			position, _ = steps[len(steps)-1].(map[string]any)
		}
		if e := t.entities[id()]; e != nil && position["z"] != nil {
			yaw, pitch := float32(num("yaw")), float32(num("pitch"))
			if !t.features.FloatTeleportAngles {
				yaw, pitch = byteAngleValue(vals["yaw"]), byteAngleValue(vals["pitch"])
			}
			previous := session.PlayerPose{
				X: e.X, Y: e.Y, Z: e.Z, Yaw: e.Yaw, Pitch: e.Pitch,
				DX: e.DX, DY: e.DY, DZ: e.DZ,
			}
			c := session.PositionCorrection{
				Flags: uint32(num("flags")),
				PlayerPose: session.PlayerPose{
					X: numberValue(position["x"]) * t.positionUnit, Y: numberValue(position["y"]) * t.positionUnit, Z: numberValue(position["z"]) * t.positionUnit,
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
	case "destroy_entity":
		delete(t.entities, id())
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

// IsEntityPacket 实体系包名判定（追踪覆盖面=位置生命周期核心五族）。
func IsEntityPacket(name string) bool {
	switch name {
	case "spawn_entity", "spawn_entity_living", "destroy_entity", "named_entity_spawn", "rel_entity_move",
		"entity_move_look", "entity_look", "entity_teleport", "sync_entity_position", "entity_velocity", "entity_status", "hurt_animation", "entity_metadata", "player_remove", "entity_destroy":
		return true
	}
	return false
}

// ApplyMovement 接收协议库已经归一化的移动事件。旧版的坐标已换算，不能再次缩放。
// 1.7 的移动包不包含落地标志，应保留之前的观测值。
func (t *Tracker) ApplyMovement(e *session.EntityEvent) {
	if e == nil || (e.Kind != session.EntityEventMove && e.Kind != session.EntityEventMoveLook) {
		return
	}
	dx, dy, dz := e.DeltaBlocks()
	t.mu.Lock()
	defer t.mu.Unlock()
	target := t.entities[e.EntityID]
	if target == nil {
		return
	}
	target.X += dx
	target.Y += dy
	target.Z += dz
	if !t.features.IntEntityID {
		target.OnGround = e.OnGround
	}
	if e.Kind == session.EntityEventMoveLook {
		target.Yaw = e.Yaw
		target.Pitch = e.Pitch
	}
}

// HandleTyped 类型化快道消费：genproto 生成结构体经族接口取字段直更实体表。
// 零中间 map 分配——拥挤压测场景实体移动包是 server→client 流量主体，
// 解释器路径（359ns/344B 每包）在本族被静态解码（16.6ns/0B）取代。
// 返回 false=类型不含本族接口（形态漂移版本），调用方回退解释器。
func (t *Tracker) HandleTyped(name string, decoded any) bool {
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
			e.X += float64(dx) * t.moveUnit
			e.Y += float64(dy) * t.moveUnit
			e.Z += float64(dz) * t.moveUnit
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
			e.X += float64(dx) * t.moveUnit
			e.Y += float64(dy) * t.moveUnit
			e.Z += float64(dz) * t.moveUnit
			e.Yaw, e.Pitch = decodeByteAngle(yaw), decodeByteAngle(pitch)
			e.OnGround = ground
		}
		return true
	}
	return false
}
