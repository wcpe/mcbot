package bot

import (
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

// 自定义 mod 协议包收发 API——mod 业务通道的自由收发面。
// 设计：SendPayload 上行 + SubscribePayload 下行订阅，语义极薄，
// 通道字节内容完全由调用方解释——mcproto 不揣测 mod 协议格式，
// 这是测试桩/压测注入/协议逆向观测的统一入口。

// SendPayload 向服务器发送自定义通道负载（play 态）。
// 例：fabric 通道同步、插件消息队列业务包、自定义 mod 上行协议。
func (b *Bot) SendPayload(channel string, data []byte) error {
	if b == nil || b.conn == nil {
		return session.ErrConnClosed
	}
	if channel == registrationName(b.Protocol, true) || channel == registrationName(b.Protocol, false) {
		b.registrationMu.Lock()
		defer b.registrationMu.Unlock()
		b.declared = nil
	}
	return b.conn.SendCustomPayload(channel, data)
}

// ChannelRegistered 只表示当前游戏阶段的本地声明已入队。重配置会清空声明。
func (b *Bot) ChannelRegistered(channel string) bool {
	if b == nil || b.conn == nil || b.conn.Conn == nil {
		return false
	}
	b.registrationMu.Lock()
	defer b.registrationMu.Unlock()
	return b.channelRegisteredLocked(channel)
}

// mcproto 负责实际声明和阶段切换。只在首次查询或声明失效后取快照，
// 避免每次下行都复制并排序整个本地及对端频道集合。
func (b *Bot) channelRegisteredLocked(channel string) bool {
	if b.conn.State() != session.StatePlay {
		return false
	}
	if b.declared == nil {
		b.declared = b.conn.PluginChannels().Local
	}
	_, found := slices.BinarySearch(b.declared, channel)
	return found
}

// SetChannelRegistration 在本轮游戏阶段幂等地声明或撤销单个频道。它不增删本地订阅。
func (b *Bot) SetChannelRegistration(channel string, register bool) error {
	if b == nil || b.conn == nil {
		return session.ErrConnClosed
	}
	if !validRegistration(b.Protocol, channel) {
		return session.ErrPayloadChannel
	}
	b.registrationMu.Lock()
	defer b.registrationMu.Unlock()
	// 快照和入队之间可能重新配置。绑定本轮发送器，禁止把上一轮的决定带到下一轮。
	send, err := b.conn.PlayPayloadSender()
	if err != nil {
		return err
	}
	if b.channelRegisteredLocked(channel) == register {
		return nil
	}
	name := registrationName(b.Protocol, register)
	data := []byte(channel)
	if namespacedChannels(b.Protocol) {
		data = modproto.ChannelRegistration([]string{channel})
	}
	if err := send(name, data); err != nil {
		return err
	}
	b.declared = nil
	return nil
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
	if sub == nil {
		return
	}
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
	// 仅追加的订阅表以本轮长度为界。回调可以再次订阅，调用时不能持读锁。
	exact, all := hub.subs[channel], hub.all
	hub.mu.RUnlock()
	for _, sub := range exact {
		if sub(channel, data) {
			return true
		}
	}
	for _, sub := range all {
		if sub(channel, data) {
			return true
		}
	}
	return false
}

func registrationName(protocol int32, register bool) string {
	if !namespacedChannels(protocol) {
		if register {
			return "REGISTER"
		}
		return "UNREGISTER"
	}
	if register {
		return modproto.RegisterChannel
	}
	return modproto.UnregisterChannel
}

// 老版按 Java 字符串长度限制频道名，允许大写和竖线。
func validRegistration(protocol int32, channel string) bool {
	if channel == "" || channel == registrationName(protocol, true) || channel == registrationName(protocol, false) {
		return false
	}
	if namespacedChannels(protocol) {
		p := modproto.SimProfile{Channels: []string{channel}}
		return p.Validate() == nil
	}
	if len(channel) > 60 || !utf8.ValidString(channel) {
		return false
	}
	units := 0
	for _, r := range channel {
		if r < 32 || r == 127 {
			return false
		}
		units++
		if r > 0xffff {
			units++
		}
	}
	return units <= 20
}
