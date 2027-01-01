package bot

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
)

// TrackedWindow 单窗口的权威状态。
type TrackedWindow struct {
	StateID   int32
	SlotCount int
	Slots     map[int16]any
	Cursor    any
}

// InventoryTracker 跟踪一个连接，窗口 0 和当前容器各保留一份。不同连接不能共用。
type InventoryTracker struct {
	mu       sync.Mutex
	windows  map[int32]*inventoryWindow
	active   int32
	selected *int32
	revision uint64
	closed   bool

	// OnChange 在锁外同步交付本次变化。连接前设置，回调不能阻塞收包。
	OnChange func(InventorySnapshot)
	// Compact 只保留数字物品摘要，适用于不需要原始组件的 IPC 消费端。
	Compact bool
}

type inventoryWindow struct {
	TrackedWindow
	full, stateKnown, cursorKnown bool
	// 增量可能早于首次全量。未见过的槽不能推断为空。
	known map[int16]bool
}

// NewInventoryTracker 创建空状态表。
func NewInventoryTracker() *InventoryTracker {
	return &InventoryTracker{windows: make(map[int32]*inventoryWindow)}
}

// Apply 兼容已有的解码结果入口。只有完整、合法的更新才能推进版本。
func (t *InventoryTracker) Apply(name string, packet map[string]any) {
	if t == nil || packet == nil {
		return
	}
	id, ok := int32Of(packet["windowId"])
	if !ok || id < -2 {
		return
	}
	state, hasState := int32Of(packet["stateId"])
	if state < 0 || (packet["stateId"] != nil && !hasState) {
		return
	}
	e := inventoryUpdate{id: id, state: state, hasState: hasState, legacy: true}
	switch name {
	case "open_window", "open_horse_window":
		e.kind = "open"
	case "close_window", "window_close":
		e.kind = "close"
	case "window_items":
		items, ok := packet["items"].([]any)
		if !ok || id < 0 {
			return
		}
		if len(items) > maxInventorySlots {
			return
		}
		e.kind, e.items = "items", items
		e.item, e.cursorKnown = packet["cursorItem"]
		if !e.cursorKnown {
			e.item, e.cursorKnown = packet["carriedItem"]
		}
	case "set_slot":
		slot, ok := int32Of(packet["slot"])
		if !ok {
			return
		}
		item, ok := packet["item"]
		if !ok {
			return
		}
		e.slot, e.item = slot, item
		switch {
		case slot == -1 && id >= -1:
			// 老调用方还会传窗口本身的编号。
			e.kind = "cursor"
		case id == -2:
			e.kind = "direct"
		case id >= 0:
			e.kind = "slot"
		default:
			return
		}
	default:
		return
	}
	// Apply 的调用方持有原始 map，收包路径则独占解码器产生的值。
	if e.items != nil {
		e.items = copyItem(e.items).([]any)
	}
	e.item = copyItem(e.item)
	t.apply(e)
}

// Window 返回窗口状态副本；副本避免调用方越过锁读取 map。
func (t *InventoryTracker) Window(windowID uint8) (stateID int32, slotCount int, slots map[int16]any, cursor any, ok bool) {
	if t == nil {
		return 0, 0, nil, nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	window := t.windows[int32(windowID)]
	if window == nil {
		return 0, 0, nil, nil, false
	}
	copied := make(map[int16]any, len(window.Slots))
	for slot, item := range window.Slots {
		copied[slot] = copyItem(item)
	}
	return window.StateID, window.SlotCount, copied, copyItem(window.Cursor), true
}

// Slot 返回单个槽位物品。
func (t *InventoryTracker) Slot(windowID uint8, slot int16) (any, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	window := t.windows[int32(windowID)]
	if window == nil {
		return nil, false
	}
	item, ok := window.Slots[slot]
	return copyItem(item), ok
}

// Cursor 返回鼠标持有物。
func (t *InventoryTracker) Cursor(windowID uint8) any {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if window := t.windows[int32(windowID)]; window != nil {
		return copyItem(window.Cursor)
	}
	return nil
}

// Summary 返回可放进动作结果的结构化摘要（按窗口 id 稳定排序）。
func (t *InventoryTracker) Summary() map[string]any {
	if t == nil {
		return map[string]any{"enabled": false}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]int, 0, len(t.windows))
	for id := range t.windows {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	windows := make([]any, 0, len(ids))
	for _, raw := range ids {
		window := t.windows[int32(raw)]
		slots := make([]any, 0, len(window.Slots))
		slotIDs := make([]int, 0, len(window.Slots))
		for slot := range window.Slots {
			slotIDs = append(slotIDs, int(slot))
		}
		sort.Ints(slotIDs)
		for _, slot := range slotIDs {
			item := window.Slots[int16(slot)]
			itemID, _ := ItemID(item)
			itemCount, _ := ItemCount(item)
			slots = append(slots, map[string]any{
				"slot": slot, "itemId": itemID, "count": itemCount,
			})
		}
		cursorID, _ := ItemID(window.Cursor)
		cursorCount, _ := ItemCount(window.Cursor)
		windows = append(windows, map[string]any{
			"windowId": raw, "stateId": window.StateID, "slotCount": window.SlotCount,
			"nonEmpty": len(window.Slots), "items": slots,
			"cursor": map[string]any{"itemId": cursorID, "count": cursorCount},
		})
	}
	return map[string]any{"enabled": true, "windows": windows}
}

// IsEmptyItem 判断槽位是否为空：present=false 或 itemCount<=0 即空。
func IsEmptyItem(item any) bool {
	if item == nil {
		return true
	}
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if id, ok := ItemID(item); ok && id < 0 {
		return true
	}
	if present, ok := m["present"].(bool); ok && !present {
		return true
	}
	if count, ok := ItemCount(item); ok && count <= 0 {
		return true
	}
	return false
}

// ItemID 提取物品数字 id（Slot/HashedSlot 通用）。
func ItemID(item any) (int32, bool) {
	if v, ok := item.(inventoryStack); ok {
		return v.id, true
	}
	m, ok := item.(map[string]any)
	if !ok {
		return 0, false
	}
	if id, ok := int32Of(m["itemId"]); ok {
		return id, true
	}
	return int32Of(m["blockId"])
}

// ItemCount 提取物品数量。
func ItemCount(item any) (int32, bool) {
	if v, ok := item.(inventoryStack); ok {
		return v.count, true
	}
	m, ok := item.(map[string]any)
	if !ok {
		return 0, false
	}
	return int32Of(m["itemCount"])
}

func int32Of(value any) (int32, bool) {
	n, ok := intOf(value)
	if v, isInt := value.(int); isInt {
		n, ok = int64(v), true
	}
	if v, isFloat := value.(float64); isFloat && v != float64(n) {
		return 0, false
	}
	if !ok || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false
	}
	return int32(n), true
}

// DescribeInventory 生成单行诊断，便于日志与动作结果。
func DescribeInventory(summary map[string]any) string {
	windows, _ := summary["windows"].([]any)
	return fmt.Sprintf("inventory windows=%d", len(windows))
}

func copyItem(value any) any { return cloneItem(value, 0) }
func cloneItem(value any, depth int) any {
	if depth > 512 {
		return nil
	}
	switch x := value.(type) {
	case map[string]any:
		dst := make(map[string]any, len(x))
		for k, v := range x {
			dst[k] = cloneItem(v, depth+1)
		}
		return dst
	case []any:
		dst := make([]any, len(x))
		for i, v := range x {
			dst[i] = cloneItem(v, depth+1)
		}
		return dst
	case []byte:
		return slices.Clone(x)
	case []int8:
		return slices.Clone(x)
	case []int32:
		return slices.Clone(x)
	case []int64:
		return slices.Clone(x)
	}
	return value
}
