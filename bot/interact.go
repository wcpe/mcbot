package bot

import "github.com/wcpe/mcproto/session"

// 物品/容器/交互行为包装——mcproto 动作原语的 bot 侧薄封装，
// 统一错误带 bot 名前缀便于压测日志定位。

// InteractEntity 交互实体（右键，如对话/骑乘/交易开口）。
func (b *Bot) InteractEntity(entityID int32) error {
	return b.conn.Interact(entityID, 0, false)
}

// ClickWindowSlot 容器槽位点击（普通左键模式）。
// 完整七模式参数走 conn.WindowClick 直接使用——薄封装只覆盖最高频形态。
func (b *Bot) ClickWindowSlot(windowID uint8, slot int16, button int8) error {
	return b.conn.WindowClick(windowID, 0, slot, button, session.ClickNormal, nil, session.EmptySlot())
}

// CloseContainer 关闭容器窗口。
func (b *Bot) CloseContainer(windowID uint8) error {
	return b.conn.CloseWindow(windowID)
}

// ClickSlotShift shift 点击槽位（容器→背包快速转移的 vanilla 路径）。
func (b *Bot) ClickSlotShift(windowID uint8, slot int16) error {
	return b.conn.WindowClick(windowID, 0, slot, 0, session.ClickShift, nil, session.EmptySlot())
}
