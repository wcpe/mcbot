package bot

// playerSlots 使用玩家菜单编号。普通容器保留自己的编号，不假定插件菜单的布局。
const (
	playerSlots       = 46
	maxInventorySlots = 1024
)

// InventoryItem 是服务端物品的数字摘要。未知、空槽、编号缺失和有效物品分别表示。
type InventoryItem struct {
	Status string
	ItemID *int32
	Count  int32
}

// InventorySlot 使用窗口内的零基槽号。
type InventorySlot struct {
	Slot int32
	Item InventoryItem
}

// InventorySnapshot 是单个窗口的副本。查询与全量含完整列表，单槽事件只含变化槽。
// Revision 在本连接内递增；StateID 是服务端事务号，可以回绕或缺省。
type InventorySnapshot struct {
	Kind                     string
	Revision                 uint64
	WindowID, ActiveWindowID int32
	StateID, SelectedSlot    *int32
	Complete                 bool
	Slots                    []InventorySlot
	Cursor                   InventoryItem
}

// Snapshot 查询玩家窗口 0 或当前容器。无效窗口和已断开的连接返回 false。
func (t *InventoryTracker) Snapshot(windowID int32) (InventorySnapshot, bool) {
	return t.snapshot(windowID, -1)
}

// Lookup 查询某一槽及同一时刻的光标与快捷栏。非法槽号返回 false。
func (t *InventoryTracker) Lookup(windowID, slot int32) (InventorySnapshot, bool) {
	if slot < 0 {
		return InventorySnapshot{}, false
	}
	return t.snapshot(windowID, slot)
}

func (t *InventoryTracker) snapshot(id, slot int32) (InventorySnapshot, bool) {
	if t == nil {
		return InventorySnapshot{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || id != 0 && id != t.active || slot >= t.limit(id) {
		return InventorySnapshot{}, false
	}
	return t.view("snapshot", id, slot), true
}

func (t *InventoryTracker) limit(id int32) int32 {
	if w := t.windows[id]; w != nil && w.full {
		return int32(w.SlotCount)
	}
	if id == 0 {
		return playerSlots
	}
	return maxInventorySlots
}

func inventoryItem(raw any, known bool) InventoryItem {
	if !known {
		return InventoryItem{Status: "unknown"}
	}
	if IsEmptyItem(raw) {
		return InventoryItem{Status: "empty"}
	}
	id, hasID := ItemID(raw)
	count, hasCount := ItemCount(raw)
	if !hasID || id < 0 || !hasCount {
		return InventoryItem{Status: "unknown_item", Count: count}
	}
	return InventoryItem{Status: "item", ItemID: &id, Count: count}
}

func (t *InventoryTracker) view(kind string, id, slot int32) InventorySnapshot {
	v := InventorySnapshot{Kind: kind, Revision: t.revision, WindowID: id, ActiveWindowID: t.active, Cursor: InventoryItem{Status: "unknown"}}
	if t.selected != nil {
		s := *t.selected
		v.SelectedSlot = &s
	}
	w := t.windows[id]
	if w != nil {
		v.Complete = w.full
		if w.stateKnown {
			s := w.StateID
			v.StateID = &s
		}
		v.Cursor = inventoryItem(w.Cursor, w.cursorKnown)
	}
	if kind != "snapshot" && kind != "items" && kind != "slot" {
		return v
	}
	n := 0
	if w != nil {
		n = w.SlotCount
	}
	if id == 0 && !v.Complete {
		n = playerSlots
	}
	start := 0
	if slot >= 0 {
		start, n = int(slot), int(slot)+1
	}
	v.Slots = make([]InventorySlot, n-start)
	for i := start; i < n; i++ {
		var raw any
		known := w != nil && (w.full || w.known[int16(i)])
		if known {
			raw = w.Slots[int16(i)]
		}
		v.Slots[i-start] = InventorySlot{Slot: int32(i), Item: inventoryItem(raw, known)}
	}
	return v
}

type inventoryUpdate struct {
	legacy                bool
	kind                  string
	id, state, slot       int32
	hasState, cursorKnown bool
	items                 []any
	item                  any
}

// 玩家背包的原始索引与窗口 0 的菜单索引不同。护甲从靴子到头盔逆序排列。
func playerMenuSlot(slot int32) int32 {
	switch {
	case slot < 0 || slot > 40:
		return -1
	case slot < 9:
		return slot + 36
	case slot < 36:
		return slot
	case slot < 40:
		return 44 - slot
	default:
		return 45
	}
}

func (t *InventoryTracker) apply(e inventoryUpdate) bool {
	return t.change(e, nil)
}

func (t *InventoryTracker) change(e inventoryUpdate, b *Bot) bool {
	t.mu.Lock()
	if t.windows == nil {
		t.windows = make(map[int32]*inventoryWindow)
	}
	if t.closed || !t.update(&e) {
		t.mu.Unlock()
		return false
	}
	if b != nil {
		b.mu.Lock()
		b.windowID = int(t.active)
		b.windowState = 0
		if w := t.windows[t.active]; w != nil && w.stateKnown {
			b.windowState = w.StateID
		}
		b.mu.Unlock()
	}
	t.revision++
	cb := t.OnChange
	var v InventorySnapshot
	if cb != nil {
		v = t.view(e.kind, e.id, e.slot)
	}
	t.mu.Unlock()
	if cb != nil {
		cb(v)
	}
	return true
}

func (t *InventoryTracker) update(e *inventoryUpdate) bool {
	switch e.kind {
	case "reset":
		clear(t.windows)
		t.active, t.selected = 0, nil
		return true
	case "unknown_component", "invalid_item":
		// 错误包没有可靠的窗口号或后续组件边界。保留开窗身份，等待服务端重发。
		clear(t.windows)
		e.id = t.active
		return true
	case "selected":
		if e.slot < 0 || e.slot > 8 {
			return false
		}
		s := e.slot
		t.selected = &s
		e.id = 0
		return true
	case "open":
		if e.id <= 0 {
			return false
		}
		delete(t.windows, t.active)
		t.active = e.id
		t.windows[e.id] = &inventoryWindow{}
		return true
	case "close":
		if e.id != t.active {
			return false
		}
		delete(t.windows, e.id)
		t.active = 0
		return true
	case "direct":
		e.kind, e.id, e.slot, e.hasState = "slot", 0, playerMenuSlot(e.slot), false
	case "cursor":
		if e.id < 0 {
			e.id = t.active
		}
	}
	// 兼容旧 Apply 调用方直接注入 uint8 窗口内容。真实收包必须先见到开窗，
	// 防止关窗后迟到的单槽包重新创建窗口。
	implicit := e.legacy && e.id > 0 && e.id <= 255
	if e.id != 0 && e.id != t.active && !implicit {
		return false
	}
	switch e.kind {
	case "items":
		if len(e.items) > maxInventorySlots || e.id == 0 && len(e.items) > playerSlots {
			return false
		}
		w := &inventoryWindow{full: true, cursorKnown: e.cursorKnown}
		w.Slots = make(map[int16]any)
		w.SlotCount = len(e.items)
		for i, item := range e.items {
			if !IsEmptyItem(item) {
				w.Slots[int16(i)] = item
			}
		}
		w.Cursor = e.item
		t.windows[e.id] = w
		e.slot = -1
	case "slot":
		if e.slot < 0 || e.slot >= t.limit(e.id) {
			return false
		}
	case "cursor":
	default:
		return false
	}
	if implicit {
		t.active = e.id
	}
	w := t.windows[e.id]
	if w == nil {
		w = &inventoryWindow{}
		t.windows[e.id] = w
	}
	switch e.kind {
	case "slot":
		slot := int16(e.slot)
		if !w.full {
			if w.known == nil {
				w.known = make(map[int16]bool)
			}
			w.known[slot] = true
			w.SlotCount = max(w.SlotCount, int(slot)+1)
		}
		if IsEmptyItem(e.item) {
			delete(w.Slots, slot)
		} else {
			if w.Slots == nil {
				w.Slots = make(map[int16]any)
			}
			w.Slots[slot] = e.item
		}
	case "cursor":
		w.Cursor, w.cursorKnown = e.item, true
	}
	if e.hasState {
		w.StateID, w.stateKnown = e.state, true
	}
	return true
}
