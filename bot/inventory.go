package bot

import (
	"fmt"
	"sort"
	"sync"
)

// 背包/窗口状态模型：消费服务端权威的 window_items/set_slot，
// 只在 Bot.Inventory 非 nil 时启用（默认关闭，避免给纯压测 Bot 增加开销）。
// 槽位值保持 schema 解码后的原始形态（763-769 Slot、770+ HashedSlot），
// 由 IsEmptyItem/ItemID/ItemCount 统一归一化。

// TrackedWindow 单窗口的权威状态。
type TrackedWindow struct {
	StateID   int32
	SlotCount int
	Slots     map[int16]any
	Cursor    any
}

// InventoryTracker 线程安全的多窗口状态表。
type InventoryTracker struct {
	mu      sync.Mutex
	windows map[uint8]*TrackedWindow
}

// NewInventoryTracker 创建空状态表。
func NewInventoryTracker() *InventoryTracker {
	return &InventoryTracker{windows: map[uint8]*TrackedWindow{}}
}

// Apply 消费一条已解码的 window_items/set_slot。其它包忽略。
func (t *InventoryTracker) Apply(name string, packet map[string]any) {
	if t == nil || packet == nil {
		return
	}
	windowID, ok := uint8Of(packet["windowId"])
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	window := t.windows[windowID]
	if window == nil {
		window = &TrackedWindow{Slots: map[int16]any{}}
		t.windows[windowID] = window
	}
	if state, ok := int32Of(packet["stateId"]); ok {
		window.StateID = state
	}
	switch name {
	case "window_items":
		items, _ := packet["items"].([]any)
		window.SlotCount = len(items)
		window.Slots = make(map[int16]any, len(items))
		for index, item := range items {
			if !IsEmptyItem(item) {
				window.Slots[int16(index)] = item
			}
		}
		window.Cursor = packet["cursorItem"]
	case "set_slot":
		slot, ok := int16Of(packet["slot"])
		if !ok {
			return
		}
		item := packet["item"]
		if slot == -1 {
			window.Cursor = item
			return
		}
		if int(slot) >= window.SlotCount {
			window.SlotCount = int(slot) + 1
		}
		if IsEmptyItem(item) {
			delete(window.Slots, slot)
		} else {
			window.Slots[slot] = item
		}
	}
}

// Window 返回窗口状态副本；副本避免调用方越过锁读取 map。
func (t *InventoryTracker) Window(windowID uint8) (stateID int32, slotCount int, slots map[int16]any, cursor any, ok bool) {
	if t == nil {
		return 0, 0, nil, nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	window := t.windows[windowID]
	if window == nil {
		return 0, 0, nil, nil, false
	}
	copied := make(map[int16]any, len(window.Slots))
	for slot, item := range window.Slots {
		copied[slot] = item
	}
	return window.StateID, window.SlotCount, copied, window.Cursor, true
}

// Slot 返回单个槽位物品。
func (t *InventoryTracker) Slot(windowID uint8, slot int16) (any, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	window := t.windows[windowID]
	if window == nil {
		return nil, false
	}
	item, ok := window.Slots[slot]
	return item, ok
}

// Cursor 返回鼠标持有物。
func (t *InventoryTracker) Cursor(windowID uint8) any {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if window := t.windows[windowID]; window != nil {
		return window.Cursor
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
		window := t.windows[uint8(raw)]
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
	m, ok := item.(map[string]any)
	if !ok {
		return 0, false
	}
	return int32Of(m["itemId"])
}

// ItemCount 提取物品数量。
func ItemCount(item any) (int32, bool) {
	m, ok := item.(map[string]any)
	if !ok {
		return 0, false
	}
	return int32Of(m["itemCount"])
}

func int32Of(value any) (int32, bool) {
	n, ok := intOf(value)
	if !ok {
		return 0, false
	}
	return int32(n), true
}

func int16Of(value any) (int16, bool) {
	n, ok := intOf(value)
	if !ok {
		return 0, false
	}
	return int16(n), true
}

func uint8Of(value any) (uint8, bool) {
	n, ok := intOf(value)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

// DescribeInventory 生成单行诊断，便于日志与动作结果。
func DescribeInventory(summary map[string]any) string {
	windows, _ := summary["windows"].([]any)
	return fmt.Sprintf("inventory windows=%d", len(windows))
}
