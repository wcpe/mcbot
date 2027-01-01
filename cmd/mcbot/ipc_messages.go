package main

import (
	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
)

const (
	ipcMessageTextBytes      = 64 << 10
	ipcMessageComponentBytes = 64 << 10
)

// 一条消息对应一个连接游标，多个订阅共享游标。任何订阅都不能替另一份订阅开启原始内容。
func (x *ipcBot) receivedMessage(in bot.ReceivedMessage) {
	msg := ipcclient.Message{Cursor: in.Cursor, ReceivedAtMS: in.ReceivedAtMS, SpawnRound: in.SpawnRound,
		Kind: string(in.Kind), Packet: in.Packet, Text: in.Text, Literal: in.Literal}
	if len(msg.Text) > ipcMessageTextBytes {
		msg.Text, msg.TextOmitted = "", true
	}
	// 先交付给本代等待者，不要求已有实时订阅，也不依赖 IPC 输出消费进度。
	x.messages.add(msg)
	if !x.observers.active.Load() {
		return
	}
	q := x.process.ipc
	var targets [ipcMaxSubscriptionsPerBot]*ipcSubscription
	n := 0
	q.mu.Lock()
	for _, s := range x.observers.byTopic[ipcTopic{category: ipcclient.CategoryMessage}] {
		targets[n] = s
		n++
	}
	q.mu.Unlock()
	for _, s := range targets[:n] {
		event := msg
		if s.component {
			if len(in.Component) > 0 && len(in.Component) <= ipcMessageComponentBytes {
				event.Component = in.Component
			} else {
				event.ComponentOmitted = true
			}
		}
		q.offerStream(s, 0, ipcEvent{Event: "message", Message: &event})
	}
}

// 控制流保留至少一半队列。先按数据长度排除必然溢出的样本，避免满载时仍为每个
// 订阅编码大帧。编码期间可能取消后重新订阅，入队时重新核对对象身份和完整帧长度。
func (q *ipcOutput) offerStream(s *ipcSubscription, epoch uint64, ev ipcEvent) {
	minBytes := 0
	if ev.DataBase64 != nil {
		minBytes = len(*ev.DataBase64)
	}
	q.mu.Lock()
	if !q.allowStreamLocked(s, epoch, minBytes) {
		q.mu.Unlock()
		return
	}
	ev.Dropped = s.dropped
	q.mu.Unlock()
	ev.ID, ev.Generation, ev.SubscriptionID = s.botID, s.generation, s.id
	ev.Category, ev.Channel = s.category, s.channel
	line := q.encode(ev)
	if line == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.allowStreamLocked(s, epoch, len(line)) {
		q.enqueueLocked(ipcFrame{line: line})
		signalIPC(q.wake)
	}
}

// 已释放的订阅不再计数，只有真正的队列拥塞才增加丢弃数。
func (q *ipcOutput) allowStreamLocked(s *ipcSubscription, epoch uint64, size int) bool {
	if s.owner.byID[s.id] != s || s.payloadEpoch != epoch || q.failure.Load() != nil {
		return false
	}
	if len(q.control) >= ipcControlFrames/2 || q.bytes+size > ipcControlBytes/2 {
		s.dropped++
		if s.category == ipcclient.CategoryPayload {
			q.stats.DroppedPayloads++
		} else if s.category == ipcclient.CategoryInventory {
			q.stats.DroppedInventory++
		} else {
			q.stats.DroppedMessages++
		}
		return false
	}
	return true
}
