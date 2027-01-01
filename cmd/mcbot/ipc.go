package main

import (
	"context"
	"errors"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/version"
)

// stdin/stdout JSON IPC 模式：行分隔 json 命令进、事件出。
// 契约对齐外部编排器驱动形态——父进程 spawn 本二进制后通过管道全生命周期
// 驱动，不需要网络端口，权限面最小。
//
// 命令（stdin，每行一个 json）：
//   {"cmd":"spawn","id":"b1","addr":"host:port","protocol":763,"username":"bot1"}
//   {"cmd":"chat","id":"b1","message":"hello"}
//   {"cmd":"command","id":"b1","text":"/tp 0 64 0"}
//   {"cmd":"move","id":"b1","x":1.5,"y":64.0,"z":-2.5}
//   {"cmd":"look_move","id":"b1","x":1.5,"y":64.0,"z":-2.5,"yaw":90.0,"pitch":0.0}
//   {"cmd":"use_item","id":"b1","hand":0}
//   {"cmd":"attack","id":"b1","entity":42}
//   {"cmd":"dig","id":"b1","x":0,"y":64,"z":0,"face":1}
//   {"cmd":"switch_item","id":"b1","slot":3}
//   {"cmd":"behave","id":"b1","role":"combat","move_hz":10}  ← 启动编排行为角色(wander/combat/digger/chatter)，允许切换和停止
//   {"cmd":"state","id":"b1","request_id":"state-1"}  ← 查询当前权威状态快照
//   {"cmd":"disconnect","id":"b1"}
//   {"cmd":"quit"}
//
// 事件（stdout，每行一个 json）：
//   {"event":"ready"}
//   {"event":"connected","id":"b1"} / {"event":"connect_failed","id":"b1","error":"..."}
//   {"event":"disconnected","id":"b1","reason":"..."}
//   {"event":"action_error","id":"b1","error":"..."}
//   {"event":"pong"}（对 {"cmd":"ping"} 的应答——活性探测）

// ipcCommand 和 ipcEvent 复用公开 ipcclient 契约，避免消费端与命令端各自维护字段。
type ipcCommand = ipcclient.Command
type ipcEvent = ipcclient.Event

type ipcSession struct {
	ctx               context.Context
	negotiatedVersion int
	registry          *version.Registry
	byProtocol        map[int32]ipcActionSet
	generations       map[string]uint64
	generationMu      sync.Mutex
	serial            uint64
	retired           chan *ipcPlayer
}

func (s *ipcSession) validate(c ipcCommand) *ipcEvent {
	if c.Restore && c.Cmd != "subscribe" && c.Cmd != registerChannelCommand {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "restore 仅适用于订阅或频道注册"}
	}
	if c.Reconnect != nil && !validReconnect(c) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "重连须指定合法的离场间隔、次数、请求和连接身份"}
	}
	if c.IncludeComponent && (c.Cmd != "subscribe" || c.Category != ipcclient.CategoryMessage) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "include_component 仅适用于消息订阅"}
	}
	if c.LifecycleEvents && c.Cmd != "spawn" {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "lifecycle_events 仅适用于 spawn"}
	}
	hasProfile := c.Loader != "" || len(c.Mods) > 0 || len(c.ModChannels) > 0
	if hasProfile && c.Cmd != "spawn" {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "加载器画像仅适用于创建连接"}
	}
	subscription := c.Cmd == "subscribe" || c.Cmd == "unsubscribe"
	wait := c.Cmd == waitMessageCommand
	payload := isPayloadAction(c.Cmd)
	if (!payload && !(c.Cmd == "subscribe" && c.Category == ipcclient.CategoryPayload) && c.Channel != "") ||
		(c.DataBase64 != nil && c.Cmd != sendPayloadCommand) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "频道或二进制字段不适用于此命令"}
	}
	if !wait && (c.AfterCursor != nil || c.SinceMS != nil || c.Contains != "" || c.MessageKind != "" || c.SpawnRound != 0 || c.LiteralOnly) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "消息条件仅适用于 wait_message"}
	}
	if !subscription && (c.SubscriptionID != "" || c.Category != "") {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "订阅字段仅适用于 subscribe 和 unsubscribe"}
	}
	if !inventoryQuery(c.Cmd) && c.WindowID != 0 {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "窗口编号仅适用于背包查询"}
	}
	if !subscription && !wait && !payload && !inventoryQuery(c.Cmd) && !isStateSnapshotCommand(c.Cmd) && c.Cmd != "cancel" && c.Cmd != "disconnect" && c.Generation != 0 {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "此命令不支持指定连接代次"}
	}
	if c.RequiredActions != nil && c.Cmd != "capabilities" {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "required_actions 仅适用于 capabilities"}
	}
	if c.Cmd == "negotiate" {
		return nil
	}
	if s.negotiatedVersion == 0 && (hasProfile || c.Reconnect != nil || subscription || wait || payload || inventoryQuery(c.Cmd) || isStateSnapshotCommand(c.Cmd) || c.Generation != 0 || c.LifecycleEvents || c.Cmd == "capabilities" || c.RequestID != "" || c.IPCVersion != 0 || c.GameProtocol != 0 || c.TimeoutMS != 0 || c.DurationMS != 0 || c.TargetRequestID != "") {
		return &ipcEvent{
			Event:     "protocol_error",
			RequestID: c.RequestID,
			ErrorCode: "ipc_negotiation_required",
			Error:     "使用能力查询或新版控制字段前必须先协商 IPC 版本",
		}
	}
	if c.IPCVersion != 0 && c.IPCVersion != s.negotiatedVersion {
		return &ipcEvent{
			Event:     "protocol_error",
			RequestID: c.RequestID,
			ErrorCode: "ipc_version_mismatch",
			Error:     "命令中的 IPC 版本与已协商版本不符",
		}
	}
	if inventoryQuery(c.Cmd) && !validInventoryQuery(c) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "请检查背包查询的标识、代次与窗口参数"}
	}
	if subscription && !validSubscription(c) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "请检查机器人、请求标识、订阅标识和事件类别"}
	}
	if wait && !validMessageWait(c) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "请检查消息等待的标识、代次、起点、条件和时限"}
	}
	if payload && !validPayloadAction(c) {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: "ipc_invalid_field", Error: "请检查插件消息的标识、代次、频道和数据字段"}
	}
	return nil
}

func (s *ipcSession) negotiate(c ipcCommand) ipcEvent {
	for _, candidate := range c.IPCVersions {
		if candidate == ipcclient.ProtocolVersion {
			s.negotiatedVersion = candidate
			return ipcEvent{
				Event:                "negotiated",
				RequestID:            c.RequestID,
				Transport:            ipcclient.TransportName,
				ApplicationVersion:   ipcApplicationVersion(),
				IPCVersion:           candidate,
				SupportedIPCVersions: []int{ipcclient.ProtocolVersion},
			}
		}
	}
	return ipcEvent{
		Event:                "protocol_error",
		RequestID:            c.RequestID,
		ErrorCode:            "ipc_version_unsupported",
		Error:                "没有可用的 IPC 协议版本",
		SupportedIPCVersions: []int{ipcclient.ProtocolVersion},
	}
}

// 能力查询会反复读取同一二进制的版本。构建信息只解析一次，连接状态仍逐次获取。
var ipcApplicationVersion = sync.OnceValue(func() string {
	info, _ := debug.ReadBuildInfo()
	return describeVersion(info, releaseVersion).Version
})

type ipcBot struct {
	process       *processControl
	b             *bot.Bot
	d             driver
	done          chan struct{}
	generation    uint64
	actions       *ipcActionRegistry
	observers     ipcObservers
	messages      ipcMessageHistory
	spawnReady    chan struct{}
	awaitingWorld atomic.Bool
	endReason     string
	recovery      *ipcRecovery
	transitions   map[int64]string
	retire        func()

	// 注册表保证唯一终态，额外的锁保证定时器发布、事件写出与断线按相同次序发生。
	mu       sync.Mutex
	stopping bool
	workers  sync.WaitGroup
}

func (x *ipcBot) stop() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopping {
		return
	}
	x.stopping = true
	x.cancelPending(ipcActionErrorConnectionEnded, "机器人连接已关闭")
	x.b.Close()
}

func (x *ipcBot) close() {
	x.stop()
	<-x.done
}

// Bot.Run 在返回前就会关闭 Done，等待中的动作也会被同时唤醒。
// 此时将终态留给 serve 统一取消，避免动作协程抢先把断线报成执行失败。
func (x *ipcBot) endingLocked() bool {
	if x.stopping {
		return true
	}
	select {
	case <-x.b.Done():
		return true
	default:
		return false
	}
}

func (x *ipcBot) serve(ev ipcEvent) {
	if x.retire != nil {
		defer x.retire()
	}
	defer close(x.done)
	err := x.runConnection(&ev)
	x.mu.Lock()
	expected := x.stopping || x.process.ctx.Err() != nil
	x.stopping = true
	x.detachObservers()
	x.cancelPending(ipcActionErrorConnectionEnded, "机器人连接已结束")
	x.messages.clear()
	x.mu.Unlock()

	// 等待已受理的动作返回后再停行为，避免晚启动的行为遗漏在清理之外。
	x.workers.Wait()
	x.d.halt()
	ev.Event, ev.Reason = "disconnected", "disconnect"
	if ev.Sequence != 0 {
		ev.Sequence++
		ev.Terminal = true
	}
	if !expected && err != nil {
		ev.ErrorCode, ev.Reason = "CONNECT_ENDED", "network_lost"
		if ev.Sequence == 0 {
			ev.Reason = "连接意外中断"
		} else if errors.Is(err, bot.ErrLoopPanic) {
			ev.Reason = "internal_error"
		} else if errors.Is(err, bot.ErrServerKick) {
			ev.Reason = "server_kick"
		}
	}
	x.endReason = ev.Reason
	x.process.emit(ev)
}

func (x *ipcBot) cancelPending(code, message string) {
	for _, action := range x.actions.cancelAll(x.generation) {
		stopIPCActionTimer(action)
		cancelIPCAction(action)
		x.emitAction(action, ipcclient.IPCActionStatusCancelled, true, &ipcActionError{code: code, message: message}, "")
	}
}

func (x *ipcBot) emitAction(action *ipcPendingAction, status string, terminal bool, actionErr error, targetRequestID string) {
	if action == nil {
		return
	}
	event := ipcEvent{
		Event:           ipcclient.IPCActionEvent,
		ID:              action.botID,
		RequestID:       action.requestID,
		Action:          action.action,
		Status:          status,
		Terminal:        terminal,
		Generation:      action.generation,
		TargetRequestID: targetRequestID,
	}
	if terminal && action.wait != nil {
		result := x.messages.release(action.wait)
		if status == ipcclient.IPCActionStatusCompleted {
			event.Message = result
		}
	}
	if actionErr != nil {
		event.ErrorCode, event.Error = actionFailure(actionErr)
	}
	x.process.emit(event)
}

func (x *ipcBot) startAsyncAction(c ipcCommand, actions ipcActionSet) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.endingLocked() {
		return &ipcActionError{code: bot.ActionErrorNotConnected, message: "机器人未连接"}
	}
	if c.RequestID == "" {
		return &ipcActionError{code: ipcActionErrorRequestRequired, message: "异步动作必须提供 request_id"}
	}
	if c.Cmd == waitMessageCommand && c.TimeoutMS == 0 {
		c.TimeoutMS = messageWaitDefaultMS
	}
	if c.TimeoutMS < 0 || c.TimeoutMS > 86400000 {
		return &ipcActionError{code: bot.ActionErrorInvalidArgument, message: "timeout_ms 应为 0..86400000"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	action := &ipcPendingAction{
		requestID:  c.RequestID,
		action:     c.Cmd,
		botID:      c.ID,
		generation: x.generation,
		cancel:     cancel,
	}
	if c.TimeoutMS > 0 {
		action.deadline = time.Now().Add(time.Duration(c.TimeoutMS) * time.Millisecond)
	}
	if err := x.actions.begin(action); err != nil {
		cancel()
		return err
	}
	// 先在收件箱中登记，再发 accepted，避免控制端见到回执后立刻发出的消息落空。
	var waitErr *ipcActionError
	if x.awaitingWorld.Load() {
		waitErr = &ipcActionError{code: ipcActionNotReady, message: "新世界尚未确认出生位置"}
	} else if c.Cmd == waitMessageCommand {
		action.wait, waitErr = x.messages.register(c, action.deadline)
	}
	x.emitAction(action, ipcclient.IPCActionStatusAccepted, false, nil, "")
	if waitErr != nil {
		cancel()
		x.completeLocked(action.requestID, ipcclient.IPCActionStatusFailed, waitErr, "")
		return nil
	}
	// 等待受理回执入队也占用动作预算。输出失败或超时后不再启动有副作用的动作。
	if x.process.ctx.Err() != nil {
		cancel()
		x.completeLocked(action.requestID, ipcclient.IPCActionStatusCancelled, &ipcActionError{code: ipcActionErrorConnectionEnded, message: "进程正在退出"}, "")
		return nil
	}
	if !action.deadline.IsZero() {
		remaining := time.Until(action.deadline)
		if remaining <= 0 {
			cancel()
			x.completeLocked(action.requestID, ipcclient.IPCActionStatusTimeout, &ipcActionError{code: ipcActionErrorTimeout, message: "动作执行超时"}, "")
			return nil
		}
		if !isPayloadAction(c.Cmd) {
			action.timer = time.AfterFunc(remaining, func() {
				x.timeoutActions(time.Now())
			})
		}
	}
	// 注册、发送和注销只做有界解码和非阻塞入队。按输入顺序完成，避免同批次乱序。
	if isPayloadAction(c.Cmd) {
		defer cancel()
		err := actions.dispatchPayload(ipcCall{ipcCommand: c, inst: x, ctx: ctx})
		status := ipcclient.IPCActionStatusCompleted
		if err != nil {
			status = ipcclient.IPCActionStatusFailed
		}
		x.completeLocked(action.requestID, status, err, "")
		return nil
	}
	x.workers.Add(1)
	go func() {
		defer x.workers.Done()
		defer func() {
			if recover() != nil {
				x.completeAction(action.requestID, ipcclient.IPCActionStatusFailed, ipcActionPanicError(), "")
				cancel()
			}
		}()
		err := actions.dispatch(ipcCall{ipcCommand: c, inst: x, ctx: ctx, waitBehavior: true, wait: action.wait})
		if err == nil {
			x.completeAction(action.requestID, ipcclient.IPCActionStatusCompleted, nil, "")
			cancel()
			return
		}
		status := ipcclient.IPCActionStatusFailed
		var outcome error = err
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = ipcclient.IPCActionStatusTimeout
			outcome = &ipcActionError{code: ipcActionErrorTimeout, message: "动作执行超时"}
		} else if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			status = ipcclient.IPCActionStatusCancelled
			outcome = &ipcActionError{code: ipcActionErrorCancelled, message: "动作已取消"}
		}
		x.completeAction(action.requestID, status, outcome, "")
		cancel()
	}()
	return nil
}

func (x *ipcBot) completeAction(requestID, status string, actionErr error, targetRequestID string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.endingLocked() {
		return
	}
	x.completeLocked(requestID, status, actionErr, targetRequestID)
}

func (x *ipcBot) completeLocked(requestID, status string, actionErr error, targetRequestID string) {
	action, ok := x.actions.finish(requestID, x.generation)
	if !ok {
		return
	}
	stopIPCActionTimer(action)
	x.emitAction(action, status, true, actionErr, targetRequestID)
}

func (x *ipcBot) timeoutActions(now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.endingLocked() {
		return
	}
	for _, action := range x.actions.expire(now, x.generation) {
		cancelIPCAction(action)
		x.emitAction(action, ipcclient.IPCActionStatusTimeout, true, &ipcActionError{code: ipcActionErrorTimeout, message: "动作执行超时"}, "")
	}
}

func (x *ipcBot) cancelAction(c ipcCommand) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.endingLocked() {
		return &ipcActionError{code: bot.ActionErrorNotConnected, message: "机器人未连接"}
	}
	if c.RequestID == "" {
		return &ipcActionError{code: ipcActionErrorRequestRequired, message: "cancel 必须提供 request_id"}
	}
	if c.TargetRequestID == "" {
		return &ipcActionError{code: bot.ActionErrorInvalidArgument, message: "cancel 必须提供 target_request_id"}
	}
	if c.TargetRequestID == c.RequestID {
		return &ipcActionError{code: bot.ActionErrorInvalidArgument, message: "cancel 不能取消自身"}
	}
	ack := &ipcPendingAction{
		requestID:  c.RequestID,
		action:     "cancel",
		botID:      c.ID,
		generation: x.generation,
	}
	if err := x.actions.begin(ack); err != nil {
		return err
	}
	x.emitAction(ack, ipcclient.IPCActionStatusAccepted, false, nil, c.TargetRequestID)
	target, ok := x.actions.cancel(c.TargetRequestID, x.generation)
	if !ok {
		x.completeLocked(ack.requestID, ipcclient.IPCActionStatusFailed, &ipcActionError{code: ipcActionErrorRequestNotFound, message: "目标动作不存在或已经结束"}, c.TargetRequestID)
		return nil
	}
	stopIPCActionTimer(target)
	cancelIPCAction(target)
	x.emitAction(target, ipcclient.IPCActionStatusCancelled, true, &ipcActionError{code: ipcActionErrorCancelled, message: "动作已取消"}, "")
	x.completeLocked(ack.requestID, ipcclient.IPCActionStatusCompleted, nil, c.TargetRequestID)
	return nil
}

// newIPCBot spawn 装配工厂。高度表世界模型常驻：无 World 则重力物理
// 整条不启动——bot 悬空不落、CollideHorizontal 墙体裁决退化直通，
// 跨维度传送后悬在真实地表之上是原版失真放大器。
func newIPCBot(c ipcCommand, shared *version.Registry) *bot.Bot {
	return &bot.Bot{
		Username:  c.Username,
		Protocol:  c.Protocol,
		SharedReg: shared, MoveHz: c.MoveHz, Entities: bot.NewEntityTrackerForVersion(c.Protocol),
		World: bot.NewWorldStore(),
	}
}
