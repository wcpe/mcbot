package bot

import (
	"fmt"

	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/session"
)

// 物品/容器/交互行为包装——mcproto 动作原语的 bot 侧薄封装，
// 统一错误带 bot 名前缀便于压测日志定位。

// InteractEntity 交互实体（右键，如对话/骑乘/交易开口）。
func (b *Bot) InteractEntity(entityID int32) error {
	if b.Entities != nil {
		if _, ok := b.Entities.Get(entityID); !ok {
			return fmt.Errorf("实体 %d 不可交互或已离开视野", entityID)
		}
	}
	return b.conn.Interact(entityID, 0, false)
}

// ClickWindowSlot 容器槽位点击（普通左键模式）。
// 完整七模式参数走 conn.WindowClick 直接使用——薄封装只覆盖最高频形态。
func (b *Bot) ClickWindowSlot(windowID uint8, slot int16, button int8) error {
	return b.conn.WindowClick(windowID, b.currentWindowState(windowID), slot, button, session.ClickNormal, nil, session.EmptySlot())
}

// CloseContainer 关闭容器窗口。
func (b *Bot) CloseContainer(windowID uint8) error {
	if err := b.conn.CloseWindow(windowID); err != nil {
		return err
	}
	// 主动关窗可能没有同名下行包，结束本轮观察，不能推测光标物品的去向。
	if b.Inventory != nil {
		b.applyInventory(inventoryUpdate{kind: "close", id: int32(windowID)})
	}
	return nil
}

// ClickSlotShift shift 点击槽位（容器→背包快速转移的 vanilla 路径）。
func (b *Bot) ClickSlotShift(windowID uint8, slot int16) error {
	return b.conn.WindowClick(windowID, b.currentWindowState(windowID), slot, 0, session.ClickShift, nil, session.EmptySlot())
}

// DragSplit 拖拽分堆组合序列（vanilla 拖拽路径）：
// start(-999) → 逐格 add → end(-999)。right=true 为右键拖拽
// （每格分发 1 件，分堆标准操作）；false 为左键拖拽（均分总量）。
// 调用前须先点击拿起物品（ClickWindowSlot 或右键拿半堆）。
// 按钮编码 mode5：左 0/1/2、右 4/5/6（start/add/end）。
func (b *Bot) DragSplit(windowID uint8, slots []int16, right bool) error {
	base := int8(0)
	if right {
		base = 4
	}
	if err := b.conn.WindowClick(windowID, b.currentWindowState(windowID), -999, base+0, session.ClickDrag, nil, session.EmptySlot()); err != nil {
		return err
	}
	for _, slot := range slots {
		if err := b.conn.WindowClick(windowID, b.currentWindowState(windowID), slot, base+1, session.ClickDrag, nil, session.EmptySlot()); err != nil {
			return err
		}
	}
	return b.conn.WindowClick(windowID, b.currentWindowState(windowID), -999, base+2, session.ClickDrag, nil, session.EmptySlot())
}

// CraftRecipe 合成请求薄封装（recipe book 路径）。
// recipe 类型随版本：763 string 标识符、768+ int64 索引。
func (b *Bot) CraftRecipe(windowID uint8, recipe any, makeAll bool) error {
	return b.conn.CraftRecipe(windowID, recipe, makeAll)
}

// SelectTrade 交易选择薄封装。
func (b *Bot) SelectTrade(index int32) error {
	return b.conn.SelectTrade(index)
}

// EnchantItem 附魔选择薄封装（button 0-2）。
func (b *Bot) EnchantItem(windowID uint8, button int8) error {
	return b.conn.EnchantItem(windowID, button)
}

func (b *Bot) currentWindowState(id uint8) int32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	// 无状态编号的旧版用单独的有符号交易流水号，零也是合法窗口。
	if profile.For(b.Protocol).Transaction {
		b.transactionID++
		return int32(b.transactionID)
	}
	if int(id) != b.windowID {
		return 0
	}
	return b.windowState
}

// SwapHotbar 将窗口槽与指定快捷栏槽交换。实际结果以服务端的库存同步为准。
func (b *Bot) SwapHotbar(windowID uint8, slot int16, hotbar int8) error {
	if hotbar < 0 || hotbar > 8 || slot < 0 {
		return session.ErrContainerField
	}
	return b.conn.WindowClick(windowID, b.currentWindowState(windowID), slot, hotbar, session.ClickHotbar, nil, session.EmptySlot())
}
