package main

import (
	"container/list"
	"strings"
	"sync/atomic"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/session"
)

const (
	ipcMaxSubscriptions       = 4096
	ipcMaxSubscriptionsPerBot = 8
	ipcMaxSubscriptionIDBytes = 128
)

func ipcStreamCapabilities() *ipcclient.EventStream {
	return &ipcclient.EventStream{
		Categories:      []string{ipcclient.CategoryBlockChange, ipcclient.CategoryInventory, ipcclient.CategoryMessage, ipcclient.CategoryPayload, ipcclient.CategoryPositionCorrection, ipcclient.CategoryState},
		MaxCommandBytes: ipcclient.MaxCommandBytes, MaxEventBytes: ipcclient.MaxEventBytes,
		MaxControlFrames: ipcControlFrames, MaxControlBytes: ipcControlBytes,
		MaxSubscriptions: ipcMaxSubscriptions, MaxSubscriptionsPerBot: ipcMaxSubscriptionsPerBot,
		MaxSubscriptionIDBytes: ipcMaxSubscriptionIDBytes,
		PayloadEncoding:        "base64", MaxChannelBytes: ipcMaxChannelBytes,
		MaxOutboundPayloadBytes: session.MaxServerboundPayloadBytes, MaxInboundPayloadBytes: session.MaxClientboundPayloadBytes,
	}
}

// 每次连接使用独立索引。同名 Bot 重新登录时，旧回调不能向新的订阅投递。
type ipcObservers struct {
	active      atomic.Bool
	rawMessages atomic.Bool
	rawCount    int
	byID        map[string]*ipcSubscription
	byTopic     map[ipcTopic]map[string]*ipcSubscription
}

// 非插件消息类别的频道恒为空。收包时只访问订阅当前类别和精确频道的监听者。
type ipcTopic struct {
	category, channel string
}

type ipcSubscription struct {
	owner        *ipcObservers
	botID        string
	generation   uint64
	id, category string
	channel      string
	payloadEpoch uint64 // 注销时递增，阻止编码中的旧事件跨过注销回执。
	component    bool
	restore      bool
	dropped      uint64
	pending      *list.Element
	coalesced    uint64
	block        ipcclient.BlockChange
	position     ipcclient.PositionCorrection
	state        ipcclient.StateSnapshot
	stateSeq     uint64
	spawnRound   uint64
}

func (s *ipcSubscription) event() ipcEvent {
	ev := ipcEvent{Event: "telemetry", ID: s.botID, Generation: s.generation, SubscriptionID: s.id, Category: s.category, Coalesced: s.coalesced}
	// 在锁内复制本次快照，编码时允许网络协程写入下一个样本。
	if s.category == ipcclient.CategoryBlockChange {
		v := s.block
		ev.Block = &v
	} else if s.category == ipcclient.CategoryPositionCorrection {
		v := s.position
		ev.Position = &v
		ev.StateSequence = s.stateSeq
		ev.SpawnRound = s.spawnRound
	} else if s.category == ipcclient.CategoryState {
		v := s.state
		ev.State = &v
		ev.StateSequence = s.stateSeq
		ev.SpawnRound = s.spawnRound
	}
	return ev
}

func (q *ipcOutput) attachLocked(s *ipcSubscription) {
	o := s.owner
	if o.byID == nil {
		o.byID = make(map[string]*ipcSubscription)
		o.byTopic = make(map[ipcTopic]map[string]*ipcSubscription)
	}
	topic := ipcTopic{s.category, s.channel}
	if o.byTopic[topic] == nil {
		o.byTopic[topic] = make(map[string]*ipcSubscription)
	}
	o.byID[s.id] = s
	o.byTopic[topic][s.id] = s
	q.subscriptions++
	if s.component {
		o.rawCount++
		o.rawMessages.Store(true)
	}
	o.active.Store(true)
}

func (q *ipcOutput) detachLocked(s *ipcSubscription) {
	if s.pending != nil {
		q.telemetry.Remove(s.pending)
		s.pending = nil
		q.stats.Discarded++
	}
	o := s.owner
	delete(o.byID, s.id)
	topic := ipcTopic{s.category, s.channel}
	delete(o.byTopic[topic], s.id)
	if len(o.byTopic[topic]) == 0 {
		delete(o.byTopic, topic)
	}
	q.subscriptions--
	if s.component {
		o.rawCount--
		o.rawMessages.Store(o.rawCount > 0)
	}
	if len(o.byID) == 0 {
		o.active.Store(false)
		o.byID = nil
		o.byTopic = nil
	}
}

func (x *ipcBot) detachObservers() {
	if !x.observers.active.Load() {
		return
	}
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range x.observers.byID {
		if s.restore && x.recovery != nil {
			x.recovery.subs = append(x.recovery.subs, ipcSubscription{id: s.id, category: s.category, channel: s.channel, component: s.component, restore: true})
		}
		q.detachLocked(s)
	}
}

func (x *ipcBot) blockChanged(bx, by, bz int32, state int64) {
	x.observe(ipcclient.CategoryBlockChange, ipcclient.BlockChange{X: bx, Y: by, Z: bz, StateID: state}, ipcclient.PositionCorrection{}, ipcclient.StateSnapshot{}, 0, 0)
}

func (x *ipcBot) corrected(p session.PlayerPose) {
	s := x.b.State()
	x.observe(ipcclient.CategoryPositionCorrection, ipcclient.BlockChange{}, ipcclient.PositionCorrection{X: p.X, Y: p.Y, Z: p.Z, Yaw: p.Yaw, Pitch: p.Pitch}, ipcclient.StateSnapshot{}, s.StateSeq, s.SpawnRound)
}

func (x *ipcBot) stateChanged(s bot.State) {
	if s.Ready {
		x.awaitingWorld.Store(false)
	}
	if !s.Ready && s.WorldSeq > 0 {
		x.invalidatePositionSamples()
	}
	snapshot := stateSnapshot(s)
	x.observe(ipcclient.CategoryState, ipcclient.BlockChange{}, ipcclient.PositionCorrection{}, snapshot, snapshot.StateSequence, snapshot.SpawnRound)
}

func stateSnapshot(s bot.State) ipcclient.StateSnapshot {
	result := ipcclient.StateSnapshot{
		Status:        "not_ready",
		Ready:         s.Ready,
		StateSequence: s.StateSeq,
		WorldSequence: s.WorldSeq,
		PoseSequence:  s.PoseSeq,
		BlockSequence: s.BlockSeq,
		SpawnRound:    s.SpawnRound,
	}
	if s.Ready {
		result.Status = "ready"
		result.Position = &ipcclient.PositionCorrection{X: s.X, Y: s.Y, Z: s.Z, Yaw: s.Yaw, Pitch: s.Pitch}
		onGround := s.OnGround
		result.OnGround = &onGround
	} else if s.WorldSeq > 0 {
		result.Status = "respawning"
		// 新轮次尚未收到权威位置，不能把上一轮编号复用到过渡状态。
		result.SpawnRound = 0
	}
	if s.HealthKnown {
		health := s.Health
		result.Health = &health
	}
	if s.FoodKnown {
		food := s.Food
		result.Food = &food
	}
	if s.DimensionKnown {
		dimension := s.Dimension
		result.Dimension = &dimension
	}
	return result
}

func (x *ipcBot) invalidatePositionSamples() {
	if !x.observers.active.Load() {
		return
	}
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range x.observers.byTopic[ipcTopic{category: ipcclient.CategoryPositionCorrection}] {
		if s.pending != nil {
			q.telemetry.Remove(s.pending)
			s.pending = nil
			q.stats.Discarded++
		}
		s.position = ipcclient.PositionCorrection{}
		s.stateSeq, s.spawnRound = 0, 0
	}
}

// 网络回调只覆盖本类别最新的固定大小结构，既不序列化也不等待下游。
func (x *ipcBot) observe(category string, block ipcclient.BlockChange, position ipcclient.PositionCorrection, state ipcclient.StateSnapshot, stateSeq, spawnRound uint64) {
	if !x.observers.active.Load() {
		return
	}
	q := x.process.ipc
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, s := range x.observers.byTopic[ipcTopic{category: category}] {
		s.block, s.position, s.state = block, position, state
		s.stateSeq, s.spawnRound = stateSeq, spawnRound
		if s.pending != nil {
			s.coalesced++
			q.stats.Coalesced++
			continue
		}
		s.pending = q.telemetry.PushBack(s)
		q.stats.PeakTelemetry = max(q.stats.PeakTelemetry, q.telemetry.Len())
		signalIPC(q.wake)
	}
}

// 只有普通 IPC 控制循环能新增订阅。断线可以并行移除，故以连接锁保护准入到回执入队。
func (p *processControl) subscription(c ipcCommand, x *ipcBot) {
	ev := ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID}
	if x == nil {
		ev.Event, ev.ErrorCode, ev.Error = "action_error", bot.ActionErrorNotConnected, "机器人未连接"
		p.emit(ev)
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	ev.Generation = x.generation
	if x.endingLocked() {
		ev.Event, ev.ErrorCode, ev.Error = "action_error", bot.ActionErrorNotConnected, "机器人未连接"
		p.emit(ev)
		return
	}
	if c.Generation != 0 && c.Generation != x.generation {
		ev.ErrorCode, ev.Error = "ipc_generation_mismatch", "订阅操作的连接代次已失效"
		p.emit(ev)
		return
	}
	ev.SubscriptionID = c.SubscriptionID
	// 自动重连也能新增监听，预算检查和回执入队必须与恢复串行。
	p.outMu.Lock()
	defer p.outMu.Unlock()
	q := p.ipc
	q.mu.Lock()
	s := x.observers.byID[c.SubscriptionID]
	var add *ipcSubscription
	switch {
	case c.Cmd == "unsubscribe" && s == nil:
		ev.ErrorCode, ev.Error = "subscription_not_found", "当前连接没有该订阅"
	case c.Cmd == "unsubscribe" && (s.category == ipcclient.CategoryPayload || s.category == ipcclient.CategoryInventory) && c.Generation == 0:
		ev.ErrorCode, ev.Error = "ipc_invalid_field", "取消该订阅必须指定连接代次"
	case c.Cmd == "unsubscribe":
		// 已被写协程取走的样本一定先于取消回执写出，仍在队列中的样本直接摘除。
		q.detachLocked(s)
		ev.Event, ev.Category, ev.Coalesced = "unsubscribed", s.category, s.coalesced
	case s != nil && (s.category != c.Category || s.channel != c.Channel || s.component != c.IncludeComponent || s.restore != c.Restore):
		ev.ErrorCode, ev.Error = "subscription_conflict", "订阅标识已用于其他类别、频道、组件或恢复选项"
	case s != nil:
		ev.Event, ev.Category, ev.Coalesced = "subscribed", s.category, s.coalesced
	case q.subscriptions >= ipcMaxSubscriptions || len(x.observers.byID) >= ipcMaxSubscriptionsPerBot:
		ev.ErrorCode, ev.Error = "subscription_limit", "订阅数已达上限"
	default:
		add = &ipcSubscription{owner: &x.observers, botID: c.ID, generation: x.generation, id: c.SubscriptionID, category: c.Category, component: c.IncludeComponent, channel: c.Channel, restore: c.Restore}
		ev.Event, ev.Category, ev.Channel = "subscribed", c.Category, c.Channel
	}
	if s != nil && ev.ErrorCode == "" {
		ev.Dropped, ev.Channel = s.dropped, s.channel
	}
	q.mu.Unlock()
	q.pushLocked(ev, add)
}

func validSubscription(c ipcCommand) bool {
	if len(c.ID) > ipcMaxSubscriptionIDBytes || strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.RequestID) == "" ||
		strings.TrimSpace(c.SubscriptionID) == "" || len(c.SubscriptionID) > ipcMaxSubscriptionIDBytes {
		return false
	}
	if c.Cmd == "unsubscribe" {
		return c.Category == ""
	}
	if c.Category == ipcclient.CategoryInventory {
		return c.Generation > 0 && len(c.RequestID) <= ipcMaxSubscriptionIDBytes
	}
	if c.Category == ipcclient.CategoryPayload {
		return c.Generation > 0 && len(c.RequestID) <= ipcMaxSubscriptionIDBytes && validPayloadChannel(c.Channel)
	}
	return c.Category == ipcclient.CategoryBlockChange || c.Category == ipcclient.CategoryMessage || c.Category == ipcclient.CategoryPositionCorrection || c.Category == ipcclient.CategoryState
}
