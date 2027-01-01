package main

import (
	"errors"
	"maps"
	"slices"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/modproto"
)

// 只在旧代 done 关闭后交接。快照中不保留回调、正文、动作或旧代队列。
type ipcRecovery struct {
	subs     []ipcSubscription
	channels map[string]struct{}
}

func (x *ipcBot) restoreConnection(id string) error {
	if err := x.restoreChannels(); err != nil {
		return err
	}
	r := x.recovery
	if len(r.subs) == 0 {
		return nil
	}
	x.process.outMu.Lock()
	defer x.process.outMu.Unlock()
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.subscriptions+len(r.subs) > ipcMaxSubscriptions {
		return errors.New("订阅容量不足")
	}
	for _, s := range r.subs {
		s.owner, s.botID, s.generation = &x.observers, id, x.generation
		q.attachLocked(&s)
	}
	r.subs = nil
	return nil
}

// 代理可在同一 TCP 上换服。此时协议库的本地声明尚在，但新后端从未看过它。
// 按频道去重，合成一帧，不触发任何游戏交互或历史请求。
func (x *ipcBot) restoreChannels() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopping || x.recovery == nil || len(x.recovery.channels) == 0 {
		return nil
	}
	channels := slices.Sorted(maps.Keys(x.recovery.channels))
	return x.b.SendPayload(modproto.RegisterChannel, modproto.ChannelRegistration(channels))
}

func (x *ipcBot) readiness() bot.ActionReadiness {
	if x.awaitingWorld.Load() {
		return bot.ActionReadiness{}
	}
	return x.b.ActionReadiness()
}

func (x *ipcBot) worldChanged(reason string) {
	if x.b.IsSpawned() {
		x.awaitingWorld.Store(true)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopping {
		return
	}
	if x.transitions == nil {
		x.transitions = make(map[int64]string)
	}
	round := x.b.SpawnEventSeq() + 1
	if len(x.transitions) < ipcControlFrames && x.transitions[round] != "reconfiguration" && x.transitions[round] != "transfer" {
		x.transitions[round] = reason
	}
	x.cancelPending("ACTION_WORLD_CHANGED", "原世界已失效")
	x.messages.changeWorld()
	x.d.halt()
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range x.observers.byID {
		if s.category == ipcclient.CategoryPayload {
			s.payloadEpoch++
		}
		if s.pending != nil {
			q.telemetry.Remove(s.pending)
			s.pending = nil
			q.stats.Discarded++
		}
	}
}

func (x *ipcBot) transitionReason(round int64) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	reason := x.transitions[round]
	delete(x.transitions, round)
	if round == 1 {
		return ""
	}
	return reason
}

// 同连接的游标仍单调递增。回看起点可以早于换服，但只能命中新轮次消息。
func (h *ipcMessageHistory) changeWorld() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries, h.waiting = nil, nil
	h.head, h.size, h.bytes = 0, 0, 0
}
