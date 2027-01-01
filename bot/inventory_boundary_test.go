package bot

import "testing"

func TestInventoryInvalidSlotPreservesState(t *testing.T) {
	tr := NewInventoryTracker()
	tr.Apply("window_items", map[string]any{"windowId": int64(0), "stateId": int64(8), "items": []any{item(12, 3)}})
	for _, slot := range []int64{-2, 1, 46, 65536} {
		tr.Apply("set_slot", map[string]any{"windowId": int64(0), "stateId": int64(9), "slot": slot, "item": item(3, 9)})
		state, size, items, _, _ := tr.Window(0)
		if id, _ := ItemID(items[0]); state != 8 || size != 1 || len(items) != 1 || id != 12 {
			t.Fatalf("非法槽 %d 污染窗口，状态 %d 长度 %d", slot, state, size)
		}
	}
}

func TestInventoryUnknownItemAndLegacyWindow(t *testing.T) {
	tr := NewInventoryTracker()
	tr.Apply("window_items", map[string]any{"windowId": uint8(7), "stateId": int32(0), "items": []any{map[string]any{"itemCount": int32(4)}, nil, item(0, 1)}})
	v, ok := tr.Snapshot(7)
	if !ok || len(v.Slots) != 3 || v.Slots[0].Item.Status != "unknown_item" || v.Slots[0].Item.Count != 4 ||
		v.Slots[1].Item.Status != "empty" || *v.Slots[2].Item.ItemID != 0 || v.Cursor.Status != "unknown" {
		t.Fatalf("旧窗口摘要不符 %+v", v)
	}
	for _, slot := range []int32{-1, 3, 32768} {
		if _, ok := tr.Lookup(7, slot); ok {
			t.Fatal("非法槽号可查询")
		}
	}
	tr.Apply("set_slot", map[string]any{"windowId": int64(1<<32 + 7), "slot": int64(0), "item": nil})
	tr.Apply("set_slot", map[string]any{"windowId": 7, "slot": 0.5, "item": nil})
	if after, ok := tr.Snapshot(7); !ok || after.Revision != v.Revision {
		t.Fatal("越界数字被截断")
	}
}

func TestInventoryDirectSlotMapping(t *testing.T) {
	for raw, want := range map[int32]int32{-1: -1, 0: 36, 8: 44, 9: 9, 35: 35, 36: 8, 39: 5, 40: 45, 41: -1} {
		if got := playerMenuSlot(raw); got != want {
			t.Fatalf("槽 %d 对应 %d，期望 %d", raw, got, want)
		}
	}
}
