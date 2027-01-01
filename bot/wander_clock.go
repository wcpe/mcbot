package bot

import "time"

// 只有确认当前世界在周期性更新时才启用。没有时间广播的自定义服仍按原节奏行走。
// 时间使用接收端单调时钟，世界年龄只用来判断时间广播是否在推进。
type wanderClock struct {
	last     time.Time
	age      int64
	periodic bool
}

// 正常每秒同步一次世界时间，额外允许半秒传输和调度抖动。
const wanderSyncGrace = 1500 * time.Millisecond

func (c *wanderClock) observe(age int64, now time.Time) {
	c.periodic = !c.last.IsZero() && age > c.age && now.Sub(c.last) <= wanderSyncGrace
	c.last, c.age = now, age
}

// 仅暂停主动漫游输入。重力、击退、落地、传送确认和显式移动继续执行。
// 恢复后的第一拍只积分当拍速度，不补发积压的步数。
func (b *Bot) canWanderLocked(now time.Time) bool {
	if b.World == nil || !b.wanderClock.periodic || now.Sub(b.wanderClock.last) <= wanderSyncGrace {
		return true
	}
	b.waitingForProgress.Store(true)
	return false
}

// 转服时的区块和位置更新可能成批抵达。连续越阶若在同一批里落地又起跳，
// 对端每拍末尾可能只看到悬空。给漫游留出连续着地的时间，允许继续平走。
// 有周期广播时还需看到落地后的世界进度，时间包本身不代表服务端已确认位置。
func (b *Bot) canWanderJumpLocked(now time.Time) bool {
	if b.wanderLandedAt.IsZero() {
		return true
	}
	return now.Sub(b.wanderLandedAt) >= 500*time.Millisecond &&
		(!b.wanderClock.periodic || b.wanderClock.last.After(b.wanderLandedAt))
}

// 部分服会在运行中关闭时间广播。确认游戏仍在推进后退回普通漫游，
// 不能把聊天、标签列表等代理消息误当成世界进度。
func (b *Bot) resumeOnWorldActivity(name string) {
	switch name {
	case "map_chunk", "unload_chunk", "block_change", "multi_block_change", "update_health", "explosion", "keep_alive":
	default:
		if !isEntityPacket(name) {
			return
		}
	}
	b.mu.Lock()
	b.wanderClock = wanderClock{}
	b.waitingForProgress.Store(false)
	b.mu.Unlock()
}
