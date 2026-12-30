package main

import (
	"strings"
	"sync"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/session"
)

const (
	waitMessageCommand   = "wait_message"
	messageHistoryCount  = 128
	messageHistoryBytes  = 256 << 10
	messageWaitLimit     = 32
	messageWaitDefaultMS = 10000
)

// 每个 ipcBot 只拥有一个连接代次。正文按条数与 UTF-8 字节数双重限额，原始组件不进历史。
// 锁内只读取窗口、登记条件和完成匹配，绝不向 IPC 输出或获取连接锁。
type ipcMessageHistory struct {
	mu                sync.Mutex
	entries           []*ipcclient.Message
	head, size, bytes int
	cursor, evicted   uint64
	evictedMS         int64
	waiting           map[*ipcMessageWait]struct{}
}

type ipcMessageWait struct {
	text, contains, kind string
	round                uint64
	since                int64
	literal              bool
	deadline             time.Time
	ready                chan struct{}
	result               *ipcclient.Message
}

func validMessageWait(c ipcCommand) bool {
	if c.Generation == 0 || strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.RequestID) == "" ||
		len(c.RequestID) > ipcMaxSubscriptionIDBytes || len(c.ID) > ipcMaxSubscriptionIDBytes ||
		(c.Text == "") == (c.Contains == "") || len(c.Text)+len(c.Contains) > 1024 ||
		(c.SinceMS != nil && (c.AfterCursor != nil || *c.SinceMS < 0)) || c.TimeoutMS < 0 || c.TimeoutMS > 86400000 {
		return false
	}
	switch session.MessageKind(c.MessageKind) {
	case "", session.MessageChat, session.MessageSystem, session.MessageActionBar:
		return true
	}
	return false
}

func (w *ipcMessageWait) matches(m *ipcclient.Message) bool {
	return !m.TextOmitted && (w.kind == "" || m.Kind == w.kind) && (w.round == 0 || m.SpawnRound == w.round) &&
		(!w.literal || m.Literal) && m.ReceivedAtMS >= w.since &&
		(w.text != "" && m.Text == w.text || w.contains != "" && strings.Contains(m.Text, w.contains))
}

func (h *ipcMessageHistory) add(m ipcclient.Message) {
	m.Component = nil
	m.ComponentOmitted = false
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.entries == nil {
		h.entries = make([]*ipcclient.Message, messageHistoryCount)
	}
	for h.size == messageHistoryCount || h.bytes+len(m.Text) > messageHistoryBytes {
		old := h.entries[h.head]
		h.evicted = old.Cursor
		h.evictedMS = max(h.evictedMS, old.ReceivedAtMS)
		h.bytes -= len(old.Text)
		h.entries[h.head] = nil
		h.head = (h.head + 1) % messageHistoryCount
		h.size--
	}
	h.cursor = m.Cursor
	h.entries[(h.head+h.size)%messageHistoryCount] = &m
	h.size++
	h.bytes += len(m.Text)
	// 多个独立等待者可以命中同一条消息。命中即摘除，防止后续同名结果覆盖它。
	for w := range h.waiting {
		if time.Now().Before(w.deadline) && w.matches(&m) {
			delete(h.waiting, w)
			w.result = &m
			close(w.ready)
		}
	}
}

// 历史扫描与实时登记在同一临界区内完成。未指定起点时从此刻之后开始，
// 显式游标过期则要求调用方重新定界，不能静默跳过被淘汰的消息。
func (h *ipcMessageHistory) register(c ipcCommand, deadline time.Time) (*ipcMessageWait, *ipcActionError) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := &ipcMessageWait{text: c.Text, contains: c.Contains, kind: c.MessageKind, round: c.SpawnRound,
		literal: c.LiteralOnly, deadline: deadline, ready: make(chan struct{})}
	after := h.cursor
	if c.AfterCursor != nil {
		after = *c.AfterCursor
		if after > h.cursor {
			return nil, &ipcActionError{code: "MESSAGE_CURSOR_INVALID", message: "消息游标超过当前连接进度"}
		}
	}
	if c.SinceMS != nil {
		w.since = *c.SinceMS
		after = h.evicted
	}
	if after < h.evicted || c.SinceMS != nil && h.evicted != 0 && w.since <= h.evictedMS {
		return nil, &ipcActionError{code: "MESSAGE_CURSOR_EXPIRED", message: "起点早于保留的消息窗口"}
	}
	if after < h.cursor {
		for i := 0; i < h.size; i++ {
			m := h.entries[(h.head+i)%messageHistoryCount]
			if m.Cursor > after && w.matches(m) {
				w.result = m
				close(w.ready)
				return w, nil
			}
		}
	}
	if len(h.waiting) >= messageWaitLimit {
		return nil, &ipcActionError{code: "MESSAGE_WAIT_LIMIT", message: "当前连接的等待数量已达上限"}
	}
	if h.waiting == nil {
		h.waiting = make(map[*ipcMessageWait]struct{})
	}
	h.waiting[w] = struct{}{}
	return w, nil
}

func (h *ipcMessageHistory) release(w *ipcMessageWait) *ipcclient.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.waiting, w)
	return w.result
}

func (h *ipcMessageHistory) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries, h.waiting = nil, nil
	h.head, h.size, h.bytes = 0, 0, 0
	h.cursor, h.evicted, h.evictedMS = 0, 0, 0
}

func (h *ipcMessageHistory) snapshot() *ipcclient.MessageHistory {
	s := &ipcclient.MessageHistory{MaxMessages: messageHistoryCount, MaxBytes: messageHistoryBytes,
		MaxWaiters: messageWaitLimit, MaxTextBytes: ipcMessageTextBytes, MaxComponentBytes: ipcMessageComponentBytes}
	if h == nil {
		return s
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s.Cursor, s.Retained, s.Waiters = h.cursor, h.size, len(h.waiting)
	if h.size != 0 {
		s.OldestCursor = h.entries[h.head].Cursor
	}
	return s
}

func (c ipcCall) waitMessage() error {
	if c.wait == nil {
		return &ipcActionError{code: "ipc_invalid_field", message: "消息等待需异步请求和连接代次"}
	}
	select {
	case <-c.wait.ready:
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}
