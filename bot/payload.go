package bot

import (
	"sync"
)

// 自定义 mod 协议包收发 API——mod 业务通道的自由收发面。
// 设计：SendPayload 上行 + SubscribePayload 下行订阅，语义极薄，
// 通道字节内容完全由调用方解释——mcproto 不揣测 mod 协议格式，
// 这是测试桩/压测注入/协议逆向观测的统一入口。

// SendPayload 向服务器发送自定义通道负载（play 态）。
// 例：fabric 通道同步、插件消息队列业务包、自定义 mod 上行协议。
func (b *Bot) SendPayload(channel string, data []byte) error {
	return b.conn.SendCustomPayload(channel, data)
}

// PayloadSubscriber 通道订阅回调。返回 true 表示消费（拦截默认分派）。
type PayloadSubscriber func(channel string, data []byte) bool

// payloadHub 通道订阅分发中心。
type payloadHub struct {
	mu   sync.RWMutex
	subs map[string][]PayloadSubscriber // 精确通道订阅
	all  []PayloadSubscriber            // 全通配订阅
}

func newPayloadHub() *payloadHub {
	return &payloadHub{subs: map[string][]PayloadSubscriber{}}
}

// SubscribePayload 订阅指定通道的入向负载。
// 同一通道可多个订阅者，按注册序调用，任一返回 true 即停止传播。
func (b *Bot) SubscribePayload(channel string, sub PayloadSubscriber) {
	b.payloadsMu.Lock()
	defer b.payloadsMu.Unlock()
	if b.payloads == nil {
		b.payloads = newPayloadHub()
	}
	b.payloads.mu.Lock()
	defer b.payloads.mu.Unlock()
	if channel == "*" {
		b.payloads.all = append(b.payloads.all, sub)
	} else {
		b.payloads.subs[channel] = append(b.payloads.subs[channel], sub)
	}
}

// dispatchPayload 入向负载分派（bot.go 消费循环调用）。
func (b *Bot) dispatchPayload(channel string, data []byte) bool {
	b.payloadsMu.RLock()
	hub := b.payloads
	b.payloadsMu.RUnlock()
	if hub == nil {
		return false
	}
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	for _, sub := range hub.subs[channel] {
		if sub(channel, data) {
			return true
		}
	}
	for _, sub := range hub.all {
		if sub(channel, data) {
			return true
		}
	}
	return false
}
