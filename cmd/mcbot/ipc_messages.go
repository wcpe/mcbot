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
	for _, s := range x.observers.byCategory[ipcclient.CategoryMessage] {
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
		q.offerMessage(s, &event)
	}
}

// 控制流保留至少一半队列。消息按顺序独立编码，积压时拒绝新样本并计数，
// 收包协程不等待下游读取。编码期间可能取消后重新订阅，入队时必须再核对对象身份。
func (q *ipcOutput) offerMessage(s *ipcSubscription, msg *ipcclient.Message) {
	q.mu.Lock()
	if s.owner.byID[s.id] != s || q.failure.Load() != nil {
		q.mu.Unlock()
		return
	}
	dropped := s.dropped
	q.mu.Unlock()
	line := q.encode(ipcEvent{Event: "message", ID: s.botID, Generation: s.generation, SubscriptionID: s.id,
		Category: s.category, Message: msg, Dropped: dropped})
	if line == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if s.owner.byID[s.id] != s || q.failure.Load() != nil {
		return
	}
	if len(q.control) >= ipcControlFrames/2 || q.bytes+len(line) > ipcControlBytes/2 {
		s.dropped++
		q.stats.DroppedMessages++
		return
	}
	q.enqueueLocked(ipcFrame{line: line})
	signalIPC(q.wake)
}
