package main

import (
	"context"
	"maps"
	"slices"

	"github.com/wcpe/mcbot/bot"
)

type ipcCall struct {
	ipcCommand
	ctx          context.Context
	inst         *ipcBot
	waitBehavior bool
	wait         *ipcMessageWait
	report       func(error)
}

type ipcActionSpec struct {
	packet string
	run    func(ipcCall) error
}

type ipcActionSet map[string]ipcActionSpec

// 异常值可能包含未脱敏的动作参数，控制端只需要稳定的失败分类。
func ipcActionPanicError() *ipcActionError {
	return &ipcActionError{code: bot.ActionErrorExecutionFailed, message: "动作异常已隔离"}
}

func (s *ipcSession) runAction(c ipcCommand, x *ipcBot, report func(error)) (err error) {
	// 旧客户端和无请求标识的同步动作都在控制循环上运行，单个处理器异常不能终止其他连接。
	defer func() {
		if recover() != nil {
			err = ipcActionPanicError()
		}
	}()
	action, registered := ipcActions[c.Cmd]
	call := ipcCall{ipcCommand: c, ctx: s.ctx, inst: x, report: report}
	if s.negotiatedVersion == 0 {
		// 保留旧客户端的同步调用和错误语义。
		if x == nil {
			return &bot.ActionError{Code: bot.ActionErrorNotConnected, Message: "机器人未连接"}
		}
		if !registered {
			return &bot.ActionError{Code: bot.ActionErrorUnsupported, Message: "未知的普通 IPC 动作"}
		}
		if x.awaitingWorld.Load() {
			return &bot.ActionError{Code: ipcActionNotReady, Message: "新世界尚未确认出生位置"}
		}
		return action.run(call)
	}
	if !registered && c.Cmd != "cancel" {
		return &bot.ActionError{Code: bot.ActionErrorUnsupported, Message: "未知的普通 IPC 动作"}
	}
	if x == nil {
		return &bot.ActionError{Code: bot.ActionErrorNotConnected, Message: "机器人未连接"}
	}
	if c.Cmd == "cancel" {
		return x.cancelAction(c)
	}
	actions, err := s.protocolActions(x.b.Protocol)
	if err != nil {
		return err
	}
	if c.RequestID != "" {
		return x.startAsyncAction(c, actions)
	}
	return actions.dispatch(call)
}

// 协商后的异步请求在工作协程中检查就绪条件，保留 accepted 和唯一终态。
func (actions ipcActionSet) dispatch(c ipcCall) error {
	if c.ctx != nil && c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if err := actions.check(c.Cmd, c.inst.readiness(), "connected"); err != nil {
		return err
	}
	return actions[c.Cmd].run(c)
}

// 同步、异步和能力查询共用实际处理器。behave 只安装本地行为，
// 具体角色及配置由 parseBehavior 校验，没有单一固定的上行包。
var ipcActions = ipcActionSet{
	registerChannelCommand:   {"custom_payload", ipcCall.payload},
	unregisterChannelCommand: {"custom_payload", ipcCall.payload},
	sendPayloadCommand:       {"custom_payload", ipcCall.payload},
	waitMessageCommand:       {run: ipcCall.waitMessage},
	"behave":                 {run: ipcCall.behave},
	"chat":                   {"chat_message", func(c ipcCall) error { return c.inst.b.Chat(c.Message) }},
	"command":                {"chat_command", func(c ipcCall) error { return c.inst.b.Command(c.Text) }},
	bot.ActionMove: {"position", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{X: c.X, Y: c.Y, Z: c.Z})
	}},
	bot.ActionMoveTo: {"position_look", func(c ipcCall) error {
		radius := c.Radius
		if radius == 0 {
			radius = .6
		}
		return c.execute(bot.ActionRequest{X: c.X, Y: c.Y, Z: c.Z, Radius: radius})
	}},
	bot.ActionLookMove: {"position_look", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{X: c.X, Y: c.Y, Z: c.Z, Yaw: c.Yaw, Pitch: c.Pitch})
	}},
	bot.ActionLook: {"look", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{Yaw: c.Yaw, Pitch: c.Pitch})
	}},
	bot.ActionUseItem: {"use_item", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{Hand: c.Hand})
	}},
	bot.ActionAttack:         {"use_entity", ipcCall.entityAction},
	bot.ActionInteractEntity: {"use_entity", ipcCall.entityAction},
	bot.ActionDig: {"block_dig", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{X: c.X, Y: c.Y, Z: c.Z, Face: int32(c.Face), DurationMS: c.DurationMS})
	}},
	bot.ActionSwitchItem: {"held_item_slot", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{Slot: c.Slot})
	}},
	bot.ActionRespawn: {"client_command", func(c ipcCall) error { return c.execute(bot.ActionRequest{}) }},
	bot.ActionCloseWindow: {"close_window", func(c ipcCall) error {
		return c.execute(bot.ActionRequest{WindowID: uint8(c.inst.b.WindowID())})
	}},
	"jump":  {"position", ipcCall.operation},
	"swing": {"arm_animation", ipcCall.operation},
}

var ipcActionNames = slices.Sorted(maps.Keys(ipcActions))

func (c ipcCall) execute(r bot.ActionRequest) error {
	r.Kind = c.Cmd
	return c.inst.b.ExecuteAction(c.ctx, r)
}

func (c ipcCall) entityAction() error {
	request := bot.ActionRequest{EntityID: c.Entity}
	if c.Cmd == bot.ActionInteractEntity {
		request.Hand = c.Hand
	}
	return c.execute(request)
}

func (c ipcCall) operation() error {
	return runOperation(c.ctx, c.inst.b, operation{Action: c.Cmd, Entity: c.Entity, Yaw: c.Yaw, Pitch: c.Pitch})
}

func (c ipcCall) behave() error {
	if c.Role == "" {
		c.Role = "wander"
	}
	plan, err := parseBehavior(c.Role, c.Target, c.Config)
	if err != nil {
		return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: "行为配置无效"}
	}
	b := c.inst.b
	if c.MoveHz != 0 {
		if err = b.SetMoveHz(c.MoveHz); err != nil {
			return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: "行为频率无效"}
		}
	}
	behaviorErrors := make(chan error, 1)
	done := c.inst.d.start(c.ctx, b, plan, func(err error) {
		if c.waitBehavior {
			select {
			case behaviorErrors <- err:
			default:
			}
			return
		}
		if c.report != nil {
			c.report(err)
		}
	})
	c.inst.process.emit(ipcEvent{Event: "behavior_changed", ID: c.ID, RequestID: c.RequestID})
	if c.waitBehavior {
		select {
		case err := <-behaviorErrors:
			return err
		case <-done:
			// 旧行为的子上下文由切换方取消，父请求本身可能仍有效。
			select {
			case err := <-behaviorErrors:
				return err
			default:
				return context.Canceled
			}
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-b.Done():
			return nil
		}
	}
	return nil
}
