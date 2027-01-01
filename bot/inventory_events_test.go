package bot

import (
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestInventoryWindowScope(t *testing.T) {
	b, _, closeConn := newWireBot(t, 768)
	defer closeConn()
	tr := NewInventoryTracker()
	b.Inventory = tr
	b.observeInventory("open_window", []byte{0xac, 2, 0, 8, 0, 1, 65})
	b.observeInventory("window_items", []byte{0xac, 2, 7, 2, 0, 3, 5, 0, 0, 0})
	b.observeInventory("set_cursor_item", []byte{4, 3, 0, 0})
	b.observeInventory("set_player_inventory", []byte{0, 9, 2, 0, 0})
	v, ok := tr.Snapshot(300)
	if !ok || b.WindowID() != 300 || !v.Complete || *v.StateID != 7 || v.Slots[1].Item.Count != 3 || v.Cursor.Count != 4 {
		t.Fatalf("宽窗口与独立光标错误 %+v", v)
	}
	if s, ok := tr.Lookup(0, 36); !ok || s.Slots[0].Item.Count != 9 || s.StateID != nil {
		t.Fatalf("原始背包编号未映射 %+v", s)
	}
	*v.Slots[1].Item.ItemID = 99
	*v.StateID = 10
	b.observeInventory("close_window", []byte{44})
	if s, ok := tr.Snapshot(300); !ok || *s.StateID != 7 || *s.Slots[1].Item.ItemID != 5 {
		t.Fatal("快照别名或宽编号截断污染窗口")
	}
	b.observeInventory("close_window", []byte{0xac, 2})
	b.observeInventory("set_slot", []byte{0xac, 2, 8, 0, 0, 0})
	if _, ok := tr.Snapshot(300); ok || b.WindowID() != 0 {
		t.Fatal("关窗后迟到数据恢复了旧窗口")
	}
	b.observeInventory("open_window", []byte{0xac, 2, 0, 8, 0, 1, 65})
	if s, ok := tr.Lookup(300, 1); !ok || s.Complete || s.Cursor.Status != "unknown" || s.Slots[0].Item.Status != "unknown" {
		t.Fatal("窗口复用残留旧值")
	}
	b.Close()
	b.observeInventory("held_item_slot", []byte{5})
	if _, ok := tr.Snapshot(0); ok {
		t.Fatal("断线仍可查询")
	}
}

func TestInventoryDirectAndLocalClose(t *testing.T) {
	b, frames, stop := newWireBot(t, 763)
	defer stop()
	b.Inventory = NewInventoryTracker()
	b.observeInventory("set_slot", []byte{254, 8, 0, 40, 1, 2, 7, 0})
	if v, ok := b.Inventory.Lookup(0, 45); !ok || v.Slots[0].Item.Count != 7 || v.StateID != nil {
		t.Fatal("旧版直接槽位错误")
	}
	b.observeInventory("open_window", []byte{1, 0, 2, '{', '}'})
	b.observeInventory("window_items", []byte{1, 4, 1, 0, 0})
	if err := b.CloseContainer(1); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Inventory.Snapshot(1); ok || b.WindowID() != 0 {
		t.Fatal("主动关窗后仍保留容器")
	}
	select {
	case frame := <-frames:
		if len(frame) != 3 || frame[1] != 0x0c || frame[2] != 1 {
			t.Fatal("主动关窗请求不符")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待主动关窗请求超时")
	}
}

func BenchmarkInventoryDelta(b *testing.B) {
	reg, err := version.NewRegistry().Load(767)
	if err != nil {
		b.Fatal(err)
	}
	x := &Bot{Protocol: 767, conn: session.NewVersionedConn(nil, reg, 767), Inventory: NewInventoryTracker()}
	x.Inventory.Compact = true
	x.Inventory.OnChange = func(v InventorySnapshot) {
		if len(v.Slots) != 1 || v.Slots[0].Item.Count != 3 {
			b.Fatal("增量错误")
		}
	}
	body := []byte{0, 7, 0, 36, 3, 5, 0, 0}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		x.observeInventory("set_slot", body)
	}
}
