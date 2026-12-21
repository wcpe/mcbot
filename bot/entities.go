package bot

import (
	"github.com/wcpe/mcproto/data"
	"sync"
)

// 实体追踪理解层：bot 对周围世界的最小感知。
// 设计取舍：只跟踪 id/类型/位置/视角——战斗压测的靶向与避障输入；
// metadata/装备/属性等高维数据不缓存（流量大、压测行为用不上，
// 需要时走 OnCustomPayload 原包通道自取）。

// Entity 一个被追踪实体。
type Entity struct {
	ID       int32
	Type     int32  // spawn_entity 的类型 id（玩家为 -1 标记）
	X, Y, Z  float64
	Yaw      float32
	Pitch    float32
	IsPlayer bool
}

// EntityTracker 实体表。并发安全。
type EntityTracker struct {
	mu           sync.RWMutex
	entities     map[int32]*Entity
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
	t := &EntityTracker{entities: map[int32]*Entity{}, playerTypeID: data.PlayerTypeID(protocol)}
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

// NearestNonPlayer 最近非玩家实体——人怪混战场合优先怪物目标。
func (t *EntityTracker) NearestNonPlayer(x, y, z float64) (*Entity, float64, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var best *Entity
	bestD := 1e18
	for _, e := range t.entities {
		if e.IsPlayer {
			continue
		}
		dx, dy, dz := e.X-x, e.Y-y, e.Z-z
		if d := dx*dx + dy*dy + dz*dz; d < bestD {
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

// 相对位移编码单位：1/4096 方块（wiki.vg 常量）。
const relMoveUnit = 1.0 / 4096.0

// handlePacket 按包名+解码值更新实体表。返回值表示是否识别。
func (t *EntityTracker) handlePacket(name string, vals map[string]any) bool {
	num := func(key string) float64 {
		switch v := vals[key].(type) {
		case float64:
			return v
		case float32:
			return float64(v)
		case int32:
			return float64(v)
		case int64:
			return float64(v)
		case int16:
			return float64(v)
		case int8:
			return float64(v)
		}
		return 0
	}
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
		typ := int32(num("type"))
		e := &Entity{
			ID:    id(),
			Type:  typ,
			X:     num("x"), Y: num("y"), Z: num("z"),
			Yaw:   float32(num("yaw")), Pitch: float32(num("pitch")),
			// 1.20.2+ 玩家经本包生成：类型 id 命中版本玩家注册表 id 即玩家
			IsPlayer: t.playerTypeID > 0 && typ == t.playerTypeID,
		}
		t.entities[e.ID] = e
		return true
	case "named_entity_spawn":
		e := &Entity{
			ID:       id(),
			Type:     -1,
			IsPlayer: true,
			X:        num("x"), Y: num("y"), Z: num("z"),
			Yaw:      float32(num("yaw")), Pitch: float32(num("pitch")),
		}
		t.entities[e.ID] = e
		return true
	case "rel_entity_move", "entity_move_look":
		if e, ok := t.entities[id()]; ok {
			e.X += num("dX") * relMoveUnit
			e.Y += num("dY") * relMoveUnit
			e.Z += num("dZ") * relMoveUnit
		}
		return true
	case "entity_teleport":
		if e, ok := t.entities[id()]; ok {
			e.X, e.Y, e.Z = num("x"), num("y"), num("z")
			e.Yaw, e.Pitch = float32(num("yaw")), float32(num("pitch"))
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
		"entity_move_look", "entity_teleport", "entity_destroy":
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
	case "rel_entity_move", "entity_move_look":
		rm, ok := decoded.(interface {
			RelMoveFields() (int32, int16, int16, int16, bool)
		})
		if !ok {
			return false
		}
		id, dx, dy, dz, _ := rm.RelMoveFields()
		if e, hit := t.entities[id]; hit {
			e.X += float64(dx) * relMoveUnit
			e.Y += float64(dy) * relMoveUnit
			e.Z += float64(dz) * relMoveUnit
		}
		return true
	case "entity_teleport":
		tp, ok := decoded.(interface {
			TeleportFields() (int32, float64, float64, float64)
		})
		if !ok {
			return false
		}
		id, x, y, z := tp.TeleportFields()
		if e, hit := t.entities[id]; hit {
			e.X, e.Y, e.Z = x, y, z
		}
		return true
	}
	return false
}
