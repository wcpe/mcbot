package main

import (
	"strings"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

const (
	inventoryCommand     = "inventory"
	inventorySlotCommand = "inventory_slot"
)

func inventoryQuery(cmd string) bool {
	return cmd == inventoryCommand || cmd == inventorySlotCommand
}

func validInventoryQuery(c ipcCommand) bool {
	return c.Generation > 0 && strings.TrimSpace(c.ID) != "" && len(c.ID) <= ipcMaxSubscriptionIDBytes &&
		strings.TrimSpace(c.RequestID) != "" && len(c.RequestID) <= ipcMaxSubscriptionIDBytes &&
		c.WindowID >= 0 && (c.Cmd == inventorySlotCommand || c.Slot == 0)
}

func (x *ipcBot) trackInventory() {
	t := bot.NewInventoryTracker()
	t.Compact = true
	t.OnChange = x.inventoryChanged
	x.b.Inventory = t
}

func inventoryDTO(v bot.InventorySnapshot) *ipcclient.InventorySnapshot {
	out := &ipcclient.InventorySnapshot{Kind: v.Kind, Revision: v.Revision, WindowID: v.WindowID,
		ActiveWindowID: v.ActiveWindowID, StateID: v.StateID, SelectedSlot: v.SelectedSlot,
		Complete: v.Complete, Cursor: ipcclient.InventoryItem(v.Cursor)}
	if len(v.Slots) > 0 {
		out.Slots = make([]ipcclient.InventorySlot, len(v.Slots))
		for i, s := range v.Slots {
			out.Slots[i] = ipcclient.InventorySlot{Slot: s.Slot, Item: ipcclient.InventoryItem(s.Item)}
		}
	}
	return out
}

func inventorySnapshot(c ipcCommand, x *ipcBot) ipcEvent {
	ev := ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID}
	if x == nil {
		ev.ErrorCode, ev.Error = bot.ActionErrorNotConnected, "机器人未连接"
		return ev
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	ev.Generation = x.generation
	if x.endingLocked() {
		ev.ErrorCode, ev.Error = bot.ActionErrorNotConnected, "机器人未连接"
		return ev
	}
	if c.Generation != x.generation {
		ev.Event, ev.ErrorCode, ev.Error = "protocol_error", "ipc_generation_mismatch", "背包查询的连接代次已失效"
		return ev
	}
	var view bot.InventorySnapshot
	var ok bool
	if c.Cmd == inventorySlotCommand {
		view, ok = x.b.Inventory.Lookup(c.WindowID, int32(c.Slot))
	} else {
		view, ok = x.b.Inventory.Snapshot(c.WindowID)
	}
	if !ok {
		ev.ErrorCode, ev.Error = bot.ActionErrorInvalidArgument, "窗口未打开或槽号越界"
		return ev
	}
	ev.Event, ev.Inventory = "inventory", inventoryDTO(view)
	return ev
}

// 同一代次内所有订阅共享修订号。单槽更新不能像位置遥测一样覆盖前一个槽。
func (x *ipcBot) inventoryChanged(v bot.InventorySnapshot) {
	if !x.observers.active.Load() {
		return
	}
	q := x.process.ipc
	var targets [ipcMaxSubscriptionsPerBot]*ipcSubscription
	n := 0
	q.mu.Lock()
	for _, s := range x.observers.byTopic[ipcTopic{category: ipcclient.CategoryInventory}] {
		targets[n] = s
		n++
	}
	q.mu.Unlock()
	if n == 0 {
		return
	}
	event := ipcEvent{Event: "inventory", Inventory: inventoryDTO(v)}
	for _, s := range targets[:n] {
		q.offerStream(s, 0, event)
	}
}
