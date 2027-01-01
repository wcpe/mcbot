package bot

// 同一 TCP 连接可能收到连续的占位重生包。只在下一次真实定位前恢复一次声明。
// 已经完成重新配置时由配置结束点恢复，普通死亡重生保留现有的游戏阶段。
func (b *Bot) worldInvalidated(reason string) {
	if reason == "reconfiguration" {
		b.resumeOnPosition = false
		b.reconfigured = true
	} else if reason != "death" && b.IsSpawned() && !b.reconfigured {
		b.resumeOnPosition = true
	}
	if b.OnWorldReset != nil {
		b.OnWorldReset(reason)
	}
}

func (b *Bot) resumePlay() error {
	if b.IsSpawned() && b.modProfile != nil {
		if err := b.announcePlay(); err != nil {
			return err
		}
	}
	if b.OnPlayResume != nil {
		return b.OnPlayResume()
	}
	return nil
}

// 换服后服务端可以复用窗口编号和状态号，旧槽位快照必须一起失效。
func (b *Bot) invalidateWindows() {
	if t := b.Inventory; t != nil {
		// 物品更新会回写 Bot 的窗口状态，不能在持有 Bot 锁时反向取背包锁。
		// 同一重置事件一起清除槽位、光标、选中槽和活动窗口，并只通知一次。
		t.apply(inventoryUpdate{kind: "reset"})
	}
}
