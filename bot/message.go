package bot

import (
	"strings"
	"time"

	"github.com/wcpe/mcproto/session"
)

// ReceivedMessage 是当前连接按到达顺序收到的消息。出生位置确认前的消息归入即将进入的轮次。
// SpawnRound 仅用于区分世界轮次，不表示玩家已经出生。
type ReceivedMessage struct {
	session.Message
	Cursor       uint64
	ReceivedAtMS int64
	SpawnRound   uint64
}

// 收包循环是游标的唯一写入者。只计入完整、可见的下行消息，失败后继续读取下一帧。
func (b *Bot) observeMessage(name string, body []byte) {
	received := time.Now().UnixMilli()
	component := b.WantMessageComponent != nil && b.WantMessageComponent()
	m, known, err := b.conn.DecodeMessage(name, body, component)
	if err != nil || !known || m.Filtered {
		return
	}
	m.Text = plainMessageText(m.Text)
	b.mu.Lock()
	round := uint64(b.spawnSeq.Load())
	if !b.motionReady {
		round++
	}
	b.mu.Unlock()
	b.messageCursor++
	b.OnMessage(ReceivedMessage{Message: m, Cursor: b.messageCursor, ReceivedAtMS: received, SpawnRound: round})
}

// 原版旧格式使用节号和 ASCII 代码。只移除已知颜色、样式、重置及十六进制颜色标记。
// 长文本通常没有格式码，此时直接保留原字符串。
func plainMessageText(s string) string {
	if !strings.Contains(s, "§") {
		return s
	}
	var out strings.Builder
	for {
		before, after, ok := strings.Cut(s, "§")
		out.WriteString(before)
		if !ok {
			break
		}
		if len(after) > 0 && strings.IndexByte("0123456789abcdefklmnorxABCDEFKLMNORX", after[0]) >= 0 {
			s = after[1:]
		} else {
			out.WriteString("§")
			s = after
		}
	}
	return out.String()
}
