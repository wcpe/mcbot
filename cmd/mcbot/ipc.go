package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"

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
}

func (s *ipcSession) validate(c ipcCommand) *ipcEvent {
	if s.negotiatedVersion == 0 && (c.RequestID != "" || c.IPCVersion != 0 || c.GameProtocol != 0) {
		return &ipcEvent{
			Event:     "protocol_error",
			RequestID: c.RequestID,
			ErrorCode: "ipc_negotiation_required",
			Error:     "使用 request_id、ipc_version 或 game_protocol 前必须先协商 IPC 版本",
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

func ipcApplicationVersion() string {
	info, _ := debug.ReadBuildInfo()
	return describeVersion(info, releaseVersion).Version
}

func ipcEmit(ev ipcEvent) {
	data, _ := json.Marshal(ev)
	fmt.Println(string(data))
}

type ipcBot struct {
	b    *bot.Bot
	d    driver
	done chan struct{}
}

func (x *ipcBot) close() { x.b.Close(); x.d.halt(); <-x.done }

func runIPC() {
	bots := map[string]*ipcBot{}
	session := &ipcSession{}
	defer func() {
		for _, x := range bots {
			x.close()
		}
	}()
	shared := version.NewRegistry()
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
		if c.Cmd == "negotiate" {
			ipcEmit(session.negotiate(c))
			continue
		}
		if protocolError := session.validate(c); protocolError != nil {
			ipcEmit(*protocolError)
			continue
		}
		id := c.ID
		report := func(err error) {
			ipcEmit(ipcEvent{Event: "action_error", ID: id, RequestID: c.RequestID, ErrorCode: structuredErrorCode(err), Error: err.Error()})
		}
		x := bots[id]
		if x != nil {
			select {
			case <-x.done:
				x.d.halt()
				delete(bots, id)
				x = nil
			default:
			}
		}
		switch c.Cmd {
		case "ping":
			ipcEmit(ipcEvent{Event: "pong", RequestID: c.RequestID})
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
			b := newIPCBot(c, shared)
			b.OnDisconnect = func(reason string) {
				ipcEmit(ipcEvent{Event: "disconnected", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Reason: reason})
			}
			if err := b.Connect(c.Addr); err != nil {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol, Error: err.Error()})
				continue
			}
			x = &ipcBot{b: b, done: make(chan struct{})}
			bots[id] = x
			ipcEmit(ipcEvent{Event: "connected", ID: id, RequestID: c.RequestID, GameProtocol: c.Protocol})
			go func(inst *ipcBot) { defer close(inst.done); _ = inst.b.Run() }(x)
		case "disconnect":
			if x != nil {
				x.close()
				delete(bots, id)
			}
		default:
			if x == nil {
				report(fmt.Errorf("机器人未连接"))
				continue
			}
			if err := x.do(c, report); err != nil {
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

func (x *ipcBot) do(c ipcCommand, report func(error)) error {
	b := x.b
	switch c.Cmd {
	case "behave":
		if c.Role == "" {
			c.Role = "wander"
		}
		plan, err := parseBehavior(c.Role, c.Target, c.Config)
		if err != nil {
			return err
		}
		if c.MoveHz != 0 {
			if err = b.SetMoveHz(c.MoveHz); err != nil {
				return err
			}
		}
		x.d.start(context.Background(), b, plan, report)
		ipcEmit(ipcEvent{Event: "behavior_changed", ID: c.ID, RequestID: c.RequestID})
		return nil
	case "chat":
		return b.Chat(c.Message)
	case "command":
		return b.Command(c.Text)
	case "move":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionMove, X: c.X, Y: c.Y, Z: c.Z})
	case "move_to":
		radius := c.Radius
		if radius <= 0 {
			radius = .6
		}
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionMoveTo, X: c.X, Y: c.Y, Z: c.Z, Radius: radius})
	case "look_move":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionLookMove, X: c.X, Y: c.Y, Z: c.Z, Yaw: c.Yaw, Pitch: c.Pitch})
	case "use_item":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionUseItem, Hand: c.Hand})
	case "attack":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionAttack, EntityID: c.Entity})
	case "dig":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionDig, X: c.X, Y: c.Y, Z: c.Z, Face: int32(c.Face)})
	case "switch_item":
		return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionSwitchItem, Slot: c.Slot})
	case "look", "jump", "swing", "respawn", "close_window", "interact_entity":
		if c.Cmd == "look" {
			return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionLook, Yaw: c.Yaw, Pitch: c.Pitch})
		}
		if c.Cmd == "respawn" {
			return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionRespawn})
		}
		if c.Cmd == "close_window" {
			return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionCloseWindow, WindowID: uint8(b.WindowID())})
		}
		if c.Cmd == "interact_entity" {
			return b.ExecuteAction(context.Background(), bot.ActionRequest{Kind: bot.ActionInteractEntity, EntityID: c.Entity})
		}
		return runOperation(context.Background(), b, operation{Action: c.Cmd, Entity: c.Entity, Yaw: c.Yaw, Pitch: c.Pitch})
	}
	return fmt.Errorf("未知命令 %q", c.Cmd)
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
