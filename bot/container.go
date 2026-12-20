package bot

import "time"

// 容器行为：开箱/窗口等待的 vanilla 流程封装。
// 窗口状态服务端权威：open_window 到达前点击无效——
// 开箱请求到窗口开启是服务端异步往返，ClickWindowSlot/CloseContainer
// 封装在 interact.go。

// OpenBlock 对方块发起交互（use_item_on，箱子/工作台等容器入口）。
func (b *Bot) OpenBlock(x, y, z int32, face int32) error {
	return b.conn.PlaceBlock(0, x, y, z, face, 0.5, 0.5, 0.5, false, b.nextSeq())
}

// WindowID 当前窗口 id（0=物品栏自身；>0 为服务端开启的容器窗口）。
func (b *Bot) WindowID() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowID
}

// WaitWindow 等待服务端开窗（超时或断开返回 false）。
func (b *Bot) WaitWindow(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b.WindowID() > 0 {
			return true
		}
		select {
		case <-b.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return false
}
