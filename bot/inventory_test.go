package bot

import "testing"

func item(id, count int64) map[string]any {
	return map[string]any{"present": true, "itemId": id, "itemCount": count}
}

// TestInventoryTrackerWindowLifecycle window_items 全量覆盖、set_slot 增量、
// 空槽删除与光标更新必须逐项准确。
func TestInventoryTrackerWindowLifecycle(t *testing.T) {
	tracker := NewInventoryTracker()
	slots := make([]any, 46)
	slots[0] = item(1, 64)
	slots[36] = item(2, 1)
	tracker.Apply("window_items", map[string]any{
		"windowId": uint8(0), "stateId": int32(3), "items": slots,
		"cursorItem": item(3, 5),
	})

	state, count, tracked, cursor, ok := tracker.Window(0)
	if !ok || state != 3 || count != 46 || len(tracked) != 2 {
		t.Fatalf("window=%v state=%d count=%d tracked=%d cursor=%v", ok, state, count, len(tracked), cursor)
	}
	if got, ok := tracker.Slot(0, 0); !ok || got == nil {
		t.Fatalf("slot0=%v", got)
	}
	if id, ok := ItemID(tracker.Cursor(0)); !ok || id != 3 {
		t.Fatalf("cursor item=%v", tracker.Cursor(0))
	}

	tracker.Apply("set_slot", map[string]any{
		"windowId": uint8(0), "stateId": int32(4), "slot": int16(36), "item": item(9, 2),
	})
	if id, _ := ItemID(mustSlot(t, tracker, 36)); id != 9 {
		t.Fatalf("set_slot 未覆盖: %v", mustSlot(t, tracker, 36))
	}
	tracker.Apply("set_slot", map[string]any{
		"windowId": uint8(0), "stateId": int32(5), "slot": int16(0),
		"item": map[string]any{"present": false, "itemCount": int64(0)},
	})
	if _, ok := tracker.Slot(0, 0); ok {
		t.Fatal("空槽应删除")
	}
	tracker.Apply("set_slot", map[string]any{
		"windowId": uint8(0), "stateId": int32(6), "slot": int16(-1), "item": item(7, 1),
	})
	if id, _ := ItemID(tracker.Cursor(0)); id != 7 {
		t.Fatalf("cursor 未更新: %v", tracker.Cursor(0))
	}
	summary := tracker.Summary()
	if summary["enabled"] != true {
		t.Fatalf("summary=%v", summary)
	}
	if windows, _ := summary["windows"].([]any); len(windows) != 1 {
		t.Fatalf("summary windows=%v", summary["windows"])
	}
}

func mustSlot(t *testing.T, tracker *InventoryTracker, slot int16) any {
	t.Helper()
	got, ok := tracker.Slot(0, slot)
	if !ok {
		t.Fatalf("槽位 %d 不存在", slot)
	}
	return got
}

// TestEmptyItemForms 覆盖 763 Slot 与 770+ HashedSlot 的空值形态。
func TestEmptyItemForms(t *testing.T) {
	for _, tc := range []struct {
		name string
		item any
		want bool
	}{
		{"nil", nil, true},
		{"present_false", map[string]any{"present": false}, true},
		{"count_zero", map[string]any{"itemCount": int64(0)}, true},
		{"count_negative", map[string]any{"itemCount": int8(-1)}, true},
		{"non_empty", map[string]any{"itemId": int64(5), "itemCount": int64(1)}, false},
	} {
		if got := IsEmptyItem(tc.item); got != tc.want {
			t.Errorf("%s: IsEmptyItem=%v 期望 %v", tc.name, got, tc.want)
		}
	}
}

// TestInventoryTrackerConcurrentAccess 压测并发读写不得触发数据竞争。
func TestInventoryTrackerConcurrentAccess(t *testing.T) {
	tracker := NewInventoryTracker()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			tracker.Apply("set_slot", map[string]any{
				"windowId": uint8(0), "stateId": int32(i), "slot": int16(i % 10), "item": item(int64(i), 1),
			})
		}
	}()
	for i := 0; i < 200; i++ {
		tracker.Slot(0, int16(i%10))
		_ = tracker.Summary()
	}
	<-done
}
