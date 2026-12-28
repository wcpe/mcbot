package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"sync"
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
	negotiatedVersion int
	registry          *version.Registry
	byProtocol        map[int32]ipcActionSet
}

func (s *ipcSession) validate(c ipcCommand) *ipcEvent {
	if c.RequiredActions != nil && c.Cmd != "capabilities" {
		return &ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "ipc_invalid_field", Error: "required_actions 仅适用于 capabilities"}
	}
	if c.Cmd == "negotiate" {
		return nil
	}
	if s.negotiatedVersion == 0 && (c.Cmd == "capabilities" || c.RequestID != "" || c.IPCVersion != 0 || c.GameProtocol != 0 || c.TimeoutMS != 0 || c.DurationMS != 0 || c.TargetRequestID != "") {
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

var ipcOutputMu sync.Mutex

func ipcEmit(ev ipcEvent) {
	ipcOutputMu.Lock()
	defer ipcOutputMu.Unlock()
	data, _ := json.Marshal(ev)
	_, _ = fmt.Fprintln(os.Stdout, string(data))
}

type ipcBot struct {
	b          *bot.Bot
	d          driver
	done       chan struct{}
	generation uint64
	actions    *ipcActionRegistry
}

func (x *ipcBot) close() {
	x.cancelPending(ipcActionErrorConnectionEnded, "机器人连接已关闭")
	x.b.Close()
	x.d.halt()
	<-x.done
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
	if actionErr != nil {
		event.ErrorCode = structuredErrorCode(actionErr)
		event.Error = actionErr.Error()
	}
	ipcEmit(event)
}

func (x *ipcBot) startAsyncAction(c ipcCommand, actions ipcActionSet) error {
	if c.RequestID == "" {
		return &ipcActionError{code: ipcActionErrorRequestRequired, message: "异步动作必须提供 request_id"}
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
	if c.TimeoutMS > 0 {
		action.timer = time.AfterFunc(time.Duration(c.TimeoutMS)*time.Millisecond, func() {
			x.timeoutActions(time.Now())
		})
	}
	x.emitAction(action, ipcclient.IPCActionStatusAccepted, false, nil, "")
	go func() {
		defer func() {
			if recover() != nil {
				x.completeAction(action.requestID, ipcclient.IPCActionStatusFailed, ipcActionPanicError(), "")
				cancel()
			}
		}()
		err := actions.dispatch(ipcCall{ipcCommand: c, inst: x, ctx: ctx, waitBehavior: true})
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
		} else if errors.Is(ctx.Err(), context.Canceled) {
			status = ipcclient.IPCActionStatusCancelled
			outcome = &ipcActionError{code: ipcActionErrorCancelled, message: "动作已取消"}
		}
		x.completeAction(action.requestID, status, outcome, "")
		cancel()
	}()
	return nil
}

func (x *ipcBot) completeAction(requestID, status string, actionErr error, targetRequestID string) {
	action, ok := x.actions.finish(requestID, x.generation)
	if !ok {
		return
	}
	stopIPCActionTimer(action)
	x.emitAction(action, status, true, actionErr, targetRequestID)
}

func (x *ipcBot) timeoutActions(now time.Time) {
	for _, action := range x.actions.expire(now, x.generation) {
		cancelIPCAction(action)
		x.emitAction(action, ipcclient.IPCActionStatusTimeout, true, &ipcActionError{code: ipcActionErrorTimeout, message: "动作执行超时"}, "")
	}
}

func (x *ipcBot) cancelAction(c ipcCommand) error {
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
		x.completeAction(ack.requestID, ipcclient.IPCActionStatusFailed, &ipcActionError{code: ipcActionErrorRequestNotFound, message: "目标动作不存在或已经结束"}, c.TargetRequestID)
		return nil
	}
	stopIPCActionTimer(target)
	cancelIPCAction(target)
	x.emitAction(target, ipcclient.IPCActionStatusCancelled, true, &ipcActionError{code: ipcActionErrorCancelled, message: "动作已取消"}, "")
	x.completeAction(ack.requestID, ipcclient.IPCActionStatusCompleted, nil, c.TargetRequestID)
	return nil
}

func runIPC() {
	bots := map[string]*ipcBot{}
	session := newIPCSession()
	var nextGeneration uint64
	defer func() {
		for _, x := range bots {
			x.close()
		}
	}()
	ipcEmit(ipcEvent{
		Event:                "ready",
		Transport:            ipcclient.TransportName,
		ApplicationVersion:   ipcApplicationVersion(),
		SupportedIPCVersions: []int{ipcclient.ProtocolVersion},
	})
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 65536), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var c ipcCommand
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			ipcEmit(ipcEvent{Event: "action_error", ErrorCode: "invalid_json", Error: err.Error()})
			continue
		}
		if protocolError := session.validate(c); protocolError != nil {
			ipcEmit(*protocolError)
			continue
		}
		if c.Cmd == "negotiate" {
			ipcEmit(session.negotiate(c))
			continue
		}
		id := c.ID
		report := func(err error) {
			ipcEmit(ipcEvent{Event: "action_error", ID: id, RequestID: c.RequestID, ErrorCode: structuredErrorCode(err), Error: err.Error()})
		}
		x := bots[id]
		if x != nil {
			select {
			case <-x.b.Done():
				<-x.done
				x.d.halt()
				delete(bots, id)
				x = nil
			default:
			}
		}
		switch c.Cmd {
		case "ping":
			ipcEmit(ipcEvent{Event: "pong", RequestID: c.RequestID})
		case "capabilities":
			ipcEmit(session.capabilities(c, x))
		case "quit":
			ipcEmit(ipcEvent{Event: "exiting", RequestID: c.RequestID, Reason: "quit"})
			return
		case "spawn":
			if c.EffectiveGameProtocol() == 0 {
				c.Protocol = 763
			} else if c.GameProtocol != 0 {
				c.Protocol = c.GameProtocol
			}
			if x != nil || id == "" || c.MoveHz < 0 || c.MoveHz > 20 {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Error: "重复或无效的 ID 或频率"})
				continue
			}
			nextGeneration++
			b := newIPCBot(c, session.registry)
			inst := &ipcBot{b: b, done: make(chan struct{}), generation: nextGeneration}
			inst.actions = newIPCActionRegistry(inst.generation)
			b.OnDisconnect = func(string) {
				inst.cancelPending(ipcActionErrorConnectionEnded, "机器人连接已断开")
			}
			if err := b.Connect(c.Addr); err != nil {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Error: err.Error()})
				continue
			}
			x = inst
			bots[id] = x
			ipcEmit(ipcEvent{Event: "connected", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Generation: x.generation})
			go func(inst *ipcBot) {
				defer close(inst.done)
				err := inst.b.Run()
				inst.cancelPending(ipcActionErrorConnectionEnded, "机器人连接已结束")
				// Run 已关闭 Done，消费端收到断线通知后立即查询也不会读到旧连接。
				if err != nil {
					ipcEmit(ipcEvent{Event: "disconnected", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Generation: inst.generation, Reason: err.Error()})
				}
			}(x)
		case "disconnect":
			if x != nil {
				x.close()
				delete(bots, id)
			}
		default:
			if err := session.runAction(c, x, report); err != nil {
				report(err)
			}
		}
	}
	if err := sc.Err(); err != nil {
		ipcEmit(ipcEvent{Event: "action_error", ErrorCode: "input_error", Error: err.Error()})
	} else {
		ipcEmit(ipcEvent{Event: "exiting", Reason: "eof"})
	}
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
