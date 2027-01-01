package main

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

const (
	registerChannelCommand   = "register_channel"
	unregisterChannelCommand = "unregister_channel"
	sendPayloadCommand       = "send_payload"
	ipcMaxChannelBytes       = 128
)

func isPayloadAction(cmd string) bool {
	return cmd == registerChannelCommand || cmd == unregisterChannelCommand || cmd == sendPayloadCommand
}

func validPayloadChannel(channel string) bool {
	if channel == "" || len(channel) > ipcMaxChannelBytes || channel == modproto.RegisterChannel || channel == modproto.UnregisterChannel {
		return false
	}
	return (modproto.SimProfile{Channels: []string{channel}}).Validate() == nil
}

func validPayloadAction(c ipcCommand) bool {
	return c.Generation > 0 && len(c.ID) <= ipcMaxSubscriptionIDBytes && strings.TrimSpace(c.ID) != "" &&
		len(c.RequestID) <= ipcMaxSubscriptionIDBytes && strings.TrimSpace(c.RequestID) != "" &&
		validPayloadChannel(c.Channel) && (c.Cmd == sendPayloadCommand) == (c.DataBase64 != nil)
}

// 先限编码长度，再检查填充和实际字节数。32767 和 32768 字节的编码同长。
// Strict 仍会跳过换行，须单独拒绝，确保同一字节串只有一种表示。
func decodePayload(value string) ([]byte, bool) {
	enc := base64.StdEncoding.Strict()
	if len(value) > enc.EncodedLen(session.MaxServerboundPayloadBytes) || len(value)%4 != 0 || strings.ContainsAny(value, "\r\n") {
		return nil, false
	}
	data, err := enc.DecodeString(value)
	return data, err == nil && len(data) <= session.MaxServerboundPayloadBytes
}

// 同步入队的请求已发出 accepted，单个处理器异常仍必须交付唯一失败终态。
func (actions ipcActionSet) dispatchPayload(c ipcCall) (err error) {
	defer func() {
		if recover() != nil {
			err = ipcActionPanicError()
		}
	}()
	return actions.dispatch(c)
}

func (c ipcCall) payload() error {
	x := c.inst
	var err error
	switch c.Cmd {
	case sendPayloadCommand:
		data, valid := decodePayload(*c.DataBase64)
		if !valid {
			return &ipcActionError{code: bot.ActionErrorInvalidArgument, message: "插件数据的 Base64 编码或长度无效"}
		}
		err = x.b.SendPayload(c.Channel, data)
	case registerChannelCommand:
		err = x.b.SetChannelRegistration(c.Channel, true)
		if err == nil && x.recovery != nil {
			if c.Restore {
				if x.recovery.channels == nil {
					x.recovery.channels = make(map[string]struct{})
				}
				x.recovery.channels[c.Channel] = struct{}{}
			} else {
				delete(x.recovery.channels, c.Channel)
			}
		}
	case unregisterChannelCommand:
		err = x.b.SetChannelRegistration(c.Channel, false)
		if err == nil {
			if x.recovery != nil {
				delete(x.recovery.channels, c.Channel)
			}
			x.invalidatePayloads(c.Channel)
		}
	}
	switch {
	case errors.Is(err, session.ErrPayloadPhase):
		return &ipcActionError{code: ipcActionNotReady, message: "当前阶段不能收发插件消息"}
	case errors.Is(err, session.ErrConnClosed):
		return &ipcActionError{code: bot.ActionErrorNotConnected, message: "机器人未连接"}
	case errors.Is(err, session.ErrChannelLimit):
		return &ipcActionError{code: "CHANNEL_LIMIT", message: "本阶段频道声明已达上限"}
	default:
		return err
	}
}

// 保留本地订阅，重新注册后仍可使用。已入队的事件先于注销终态，正在编码的旧数据失效。
func (x *ipcBot) invalidatePayloads(channel string) {
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range x.observers.byTopic[ipcTopic{ipcclient.CategoryPayload, channel}] {
		s.payloadEpoch++
	}
}

// 每个连接只装一个观察钩子，不为每次订阅创建网络回调。先取有界快照，再在队列锁外
// 核对本轮 play 的声明并编码。服务端即使在注销后继续发包也不能穿透到本地监听者。
func (x *ipcBot) receivedPayload(channel string, data []byte) {
	if !x.observers.active.Load() || len(data) > session.MaxClientboundPayloadBytes {
		return
	}
	var targets [ipcMaxSubscriptionsPerBot]struct {
		sub   *ipcSubscription
		epoch uint64
	}
	n := 0
	q := x.process.ipc
	q.mu.Lock()
	for _, s := range x.observers.byTopic[ipcTopic{ipcclient.CategoryPayload, channel}] {
		targets[n].sub, targets[n].epoch = s, s.payloadEpoch
		n++
	}
	q.mu.Unlock()
	if n == 0 || !x.b.ChannelRegistered(channel) {
		return
	}
	value := base64.StdEncoding.EncodeToString(data)
	for _, target := range targets[:n] {
		q.offerStream(target.sub, target.epoch, ipcEvent{Event: "payload", DataBase64: &value})
	}
}
