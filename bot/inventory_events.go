package bot

import (
	"errors"

	"github.com/wcpe/mcproto/session"
)

// 收包循环结束前清理。主动关闭和已读入缓冲的最后几帧可能并发，失效后不再接受更新。
func (t *InventoryTracker) disconnect() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.windows)
	t.active, t.selected, t.closed = 0, nil, true
}

func (b *Bot) applyInventory(e inventoryUpdate) {
	b.Inventory.change(e, b)
}

// 只有服务端下行改变物品和选中槽。旧的 Go 入口仍允许读取 schema 原始值，
// 普通 IPC 只缓存摘要，不保留组件正文和 NBT。
func (b *Bot) observeInventory(name string, body []byte) {
	if name == "held_item_slot" {
		if len(body) != 1 {
			return
		}
		fields, ok, err := b.conn.DecodeClientbound(name, body)
		if slot, valid := int32Of(fields["slot"]); err == nil && ok && valid {
			b.applyInventory(inventoryUpdate{kind: "selected", slot: slot})
		}
		return
	}
	packet, known, err := b.conn.DecodeContainerEvent(name, body)
	if !known {
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, session.ErrUnknownSlotComponent):
			b.applyInventory(inventoryUpdate{kind: "unknown_component"})
		case errors.Is(err, session.ErrContainerItem):
			b.applyInventory(inventoryUpdate{kind: "invalid_item"})
		}
		return
	}
	e := inventoryUpdate{id: packet.WindowID, slot: packet.Slot, state: packet.StateID, hasState: packet.HasStateID}
	switch packet.Kind {
	case session.ContainerEventOpen, session.ContainerEventOpenHorse:
		e.kind = "open"
	case session.ContainerEventClose:
		e.kind = "close"
	case session.ContainerEventItems:
		if len(packet.Items) > maxInventorySlots || e.id == 0 && len(packet.Items) > playerSlots {
			b.applyInventory(inventoryUpdate{kind: "invalid_item"})
			return
		}
		e.kind, e.cursorKnown = "items", packet.HasStateID
		e.items = make([]any, len(packet.Items))
		for i, item := range packet.Items {
			e.items[i] = stackSummary(item)
		}
		e.item = stackSummary(packet.CarriedItem)
	case session.ContainerEventSlot:
		e.kind, e.item = "slot", stackSummary(packet.Item)
	case session.ContainerEventInventorySlot:
		e.kind, e.item = "direct", stackSummary(packet.Item)
	case session.ContainerEventCursor:
		e.kind, e.id, e.item = "cursor", -1, stackSummary(packet.CarriedItem)
	default:
		return
	}
	if !b.Inventory.Compact && (name == "window_items" || name == "set_slot") {
		if raw, ok, err := b.conn.DecodeClientbound(name, body); ok && err == nil {
			if name == "window_items" {
				if items, ok := raw["items"].([]any); ok && len(items) == len(e.items) {
					e.items = items
					if cursor, exists := raw["cursorItem"]; exists {
						e.item = cursor
						e.cursorKnown = true
					} else if carried, exists := raw["carriedItem"]; exists {
						e.item = carried
						e.cursorKnown = true
					}
				}
			} else if item, ok := raw["item"]; ok {
				e.item = item
			}
		}
	}
	b.applyInventory(e)
}

type inventoryStack struct{ id, count int32 }

func stackSummary(item session.ContainerItem) any {
	if item.Empty() {
		return nil
	}
	return inventoryStack{item.ItemID, item.Count}
}
