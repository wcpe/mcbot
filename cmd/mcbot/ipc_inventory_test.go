package main

import (
	"io"
	"testing"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

func TestIPCInventoryWire(t *testing.T) {
	c, ln := lifecycleClient(t)
	a := messageConnect(t, c, ln, "a", 763, 1)
	b := messageConnect(t, c, ln, "b", 767, 1)
	query := func(id string, gen uint64, slot int16) *ipcclient.InventorySnapshot {
		t.Helper()
		cmd := ipcCommand{Cmd: "inventory", ID: id, RequestID: "read", Generation: gen}
		if slot >= 0 {
			cmd.Cmd, cmd.Slot = "inventory_slot", slot
		}
		messageSend(t, c, cmd)
		ev := messageNext(t, c, "inventory", id)
		if ev.RequestID != "read" || ev.Generation != gen || ev.SubscriptionID != "" || ev.Inventory == nil || ev.Inventory.Kind != "snapshot" {
			t.Fatalf("查询归属不符 %+v", ev)
		}
		return ev.Inventory
	}
	pushed := func(id, kind string) *ipcclient.InventorySnapshot {
		t.Helper()
		ev := messageNext(t, c, "inventory", id)
		if ev.SubscriptionID != "sub" || ev.Category != "inventory" || ev.Generation != 1 || ev.RequestID != "" || ev.Inventory == nil || ev.Inventory.Kind != kind {
			t.Fatalf("增量归属或类型不符 %+v / %+v", ev, ev.Inventory)
		}
		return ev.Inventory
	}
	for _, id := range []string{"a", "b"} {
		if v := query(id, 1, -1); v.Complete || v.Revision != 0 || len(v.Slots) != 46 || v.Slots[0].Item.Status != "unknown" || v.SelectedSlot != nil || v.Cursor.Status != "unknown" || v.StateID != nil {
			t.Fatal("首次同步前出现预估物品")
		}
		messageSend(t, c, ipcCommand{Cmd: "subscribe", ID: id, Generation: 1, RequestID: "watch", Category: "inventory", SubscriptionID: "sub"})
		messageNext(t, c, "subscribed", id)
	}
	// 763 的 present、VarInt 编号 300、字节数量、空 NBT。767 的数量在前，带 damage 组件。
	lifecycleWrite(t, a, []byte{0x14, 0, 1, 0, 0, 0})
	if v := pushed("a", "slot"); v.Complete || v.Slots[0].Item.Status != "empty" || v.Revision != 1 {
		t.Fatal("早到清空丢失")
	}
	if v := query("a", 1, -1); v.Slots[0].Item.Status != "empty" || v.Slots[1].Item.Status != "unknown" {
		t.Fatal("未知槽与空槽混淆")
	}
	lifecycleWrite(t, a, []byte{0x12, 0, 2, 2, 1, 0xac, 2, 7, 0, 0, 0})
	v := pushed("a", "items")
	if !v.Complete || *v.StateID != 2 || len(v.Slots) != 2 || *v.Slots[0].Item.ItemID != 300 || v.Slots[0].Item.Count != 7 || v.Cursor.Status != "empty" {
		t.Fatalf("763 全量不符 %+v", v)
	}
	lifecycleWrite(t, b, []byte{0x13, 0, 0, 2, 0, 3, 0xac, 2, 1, 0, 3, 7, 0})
	if v := pushed("b", "items"); *v.StateID != 0 || *v.Slots[1].Item.ItemID != 300 || v.Slots[1].Item.Count != 3 {
		t.Fatal("767 组件物品错误")
	}
	lifecycleWrite(t, a, []byte{0x4d, 0})
	if v := pushed("a", "selected"); v.SelectedSlot == nil || *v.SelectedSlot != 0 {
		t.Fatal("合法零槽被省略")
	}
	lifecycleWrite(t, a, []byte{0x14, 255, 3, 255, 255, 1, 2, 4, 0})
	if v := pushed("a", "cursor"); v.Cursor.Count != 4 || *v.StateID != 3 || v.WindowID != 0 {
		t.Fatal("光标状态未推进")
	}
	lifecycleWrite(t, a, []byte{0x14, 0, 4, 0, 0, 1, 0xac, 2, 2, 0})
	if v := pushed("a", "slot"); len(v.Slots) != 1 || v.Slots[0].Item.Count != 2 {
		t.Fatal("单槽变化错误")
	}
	lifecycleWrite(t, a, []byte{0x14, 0, 5, 0, 2, 0})
	lifecycleWrite(t, a, []byte{0x4d, 9})
	messageFence(t, a, 763)
	messageSend(t, c, ipcCommand{Cmd: "inventory_slot", ID: "a", RequestID: "bad", Generation: 1, Slot: 2})
	if e := messageNext(t, c, "action_error", "a"); e.ErrorCode != "ACTION_INVALID_ARGUMENT" {
		t.Fatal("越界查询未拒绝")
	}
	if v := query("a", 1, 0); v.Revision != 5 || *v.StateID != 4 || v.Cursor.Count != 4 || *v.SelectedSlot != 0 || v.Slots[0].Item.Count != 2 {
		t.Fatal("非法更新污染状态")
	}
	if v := query("b", 1, 0); v.SelectedSlot != nil || v.Cursor.Status != "empty" || v.Slots[0].Item.Status != "empty" || v.Revision != 1 {
		t.Fatal("不同机器人状态串用")
	}
	// 未知组件没有可跳过的长度，禁止把部分结果当成已同步。
	lifecycleWrite(t, b, []byte{0x15, 0, 2, 0, 0, 1, 1, 1, 0, 127})
	if v := pushed("b", "unknown_component"); v.Complete || v.StateID != nil {
		t.Fatal("未知组件留下旧版本")
	}
	if v := query("b", 1, 1); v.Slots[0].Item.Status != "unknown" {
		t.Fatal("未知组件未失效")
	}
	lifecycleWrite(t, b, []byte{0x13, 0, 3, 2, 0, 0, 1, 4, 0, 0})
	if v := pushed("b", "items"); !v.Complete || v.Cursor.Count != 1 || v.Slots[1].Item.Status != "empty" {
		t.Fatal("重同步未覆盖旧槽和光标")
	}
	lifecycleWrite(t, a, []byte{0x12, 0, 0, 2, 0, 0, 0})
	pushed("a", "items")
	if v := query("a", 1, 0); *v.StateID != 0 || v.Cursor.Status != "empty" || v.Slots[0].Item.Status != "empty" {
		t.Fatal("全量回绕未纠正")
	}
	lifecycleRespawn(t, a)
	if v := pushed("a", "reset"); v.SelectedSlot != nil || v.Cursor.Status != "unknown" || v.Complete {
		t.Fatal("重生未清空")
	}
	if v := query("a", 1, 0); v.Slots[0].Item.Status != "unknown" {
		t.Fatal("重生仍有旧槽")
	}
	messageSend(t, c, ipcCommand{Cmd: "unsubscribe", ID: "b", RequestID: "off", SubscriptionID: "sub", Generation: 1})
	messageNext(t, c, "unsubscribed", "b")
	lifecycleWrite(t, b, []byte{0x53, 8})
	messageFence(t, b, 767)
	if v := query("b", 1, 0); *v.SelectedSlot != 8 {
		t.Fatal("取消订阅不应停止跟踪")
	}
	a.Close()
	messageNext(t, c, "disconnected", "a")
	messageConnect(t, c, ln, "a", 763, 2)
	messageSend(t, c, ipcCommand{Cmd: "inventory", ID: "a", RequestID: "old", Generation: 1})
	if ev := messageNext(t, c, "protocol_error", "a"); ev.ErrorCode != "ipc_generation_mismatch" {
		t.Fatal("接受了旧代查询")
	}
	if v := query("a", 2, 0); v.Revision != 0 || v.Slots[0].Item.Status != "unknown" {
		t.Fatal("重连沿用了旧背包")
	}
}

func TestIPCInventoryAdmissionAndBudget(t *testing.T) {
	s := newIPCSession()
	if ev := s.validate(ipcCommand{Cmd: "inventory"}); ev == nil || ev.ErrorCode != "ipc_negotiation_required" {
		t.Fatal("未协商允许查询")
	}
	s.negotiatedVersion = 1
	for _, cmd := range []ipcCommand{{Cmd: "inventory", ID: "a", RequestID: "r"}, {Cmd: "inventory_slot", Generation: 1, ID: "a"}, {Cmd: "subscribe", ID: "a", RequestID: "r", Category: "inventory", SubscriptionID: "s"}, {Cmd: "ping", WindowID: 1}} {
		if ev := s.validate(cmd); ev == nil || ev.ErrorCode != "ipc_invalid_field" {
			t.Fatalf("应拒绝 %+v", cmd)
		}
	}
	p := newTestIPCOutput(t, io.Discard)
	q := p.ipc
	x := &ipcBot{process: p, b: &bot.Bot{}, generation: 1}
	x.trackInventory()
	p.subscription(ipcCommand{Cmd: "subscribe", ID: "a", RequestID: "on", Category: "inventory", Generation: 1, SubscriptionID: "s"}, x)
	readQueued(t, q, "subscribed")
	for i := 0; i < ipcControlFrames/2+1; i++ {
		x.inventoryChanged(bot.InventorySnapshot{Kind: "reset", Revision: uint64(i + 1)})
	}
	if q.stats.DroppedInventory != 1 || q.stats.DroppedMessages != 0 || q.stats.DroppedPayloads != 0 || x.observers.byID["s"].dropped != 1 {
		t.Fatal("背包输出拥塞未独立计数")
	}
}
