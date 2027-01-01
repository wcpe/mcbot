package ipcclient

// CategoryInventory 订阅当前连接的服务端背包更新。
const CategoryInventory = "inventory"

// InventoryItem 区分未知、空、未知物品和已知物品。数字编号只在当前游戏协议内有意义。
type InventoryItem struct {
	Status string `json:"status"`
	ItemID *int32 `json:"item_id,omitempty"`
	Count  int32  `json:"count,omitempty"`
}

// InventorySlot 记录窗口槽号与该槽当前物品。
type InventorySlot struct {
	Slot int32         `json:"slot"`
	Item InventoryItem `json:"item"`
}

// InventorySnapshot 是一次背包查询或订阅更新。按连接代次和 Revision 判断增量是否连续。
type InventorySnapshot struct {
	Kind           string          `json:"kind"`
	Revision       uint64          `json:"revision"`
	WindowID       int32           `json:"window_id"`
	ActiveWindowID int32           `json:"active_window_id"`
	StateID        *int32          `json:"state_id,omitempty"`
	SelectedSlot   *int32          `json:"selected_slot,omitempty"`
	Complete       bool            `json:"complete"`
	Slots          []InventorySlot `json:"slots,omitempty"`
	Cursor         InventoryItem   `json:"cursor"`
}
