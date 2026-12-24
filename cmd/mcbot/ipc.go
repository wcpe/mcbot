package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/wcpe/mcbot/bot"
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

type ipcCommand struct {
	Cmd      string          `json:"cmd"`
	ID       string          `json:"id"`
	Addr     string          `json:"addr"`
	Protocol int32           `json:"protocol"`
	Username string          `json:"username"`
	Message  string          `json:"message"`
	Text     string          `json:"text"`
	X        float64         `json:"x"`
	Y        float64         `json:"y"`
	Z        float64         `json:"z"`
	Yaw      float32         `json:"yaw"`
	Pitch    float32         `json:"pitch"`
	Hand     int32           `json:"hand"`
	Entity   int32           `json:"entity"`
	Face     int8            `json:"face"`
	Slot     int16           `json:"slot"`
	Role     string          `json:"role"`
	MoveHz   int             `json:"move_hz"`
	Config   json.RawMessage `json:"config"`
	Target   string          `json:"target"`
}

type ipcEvent struct {
	Event  string `json:"event"`
	ID     string `json:"id,omitempty"`
	Error  string `json:"error,omitempty"`
	Reason string `json:"reason,omitempty"`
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
	defer func() {
		for _, x := range bots {
			x.close()
		}
	}()
	shared := version.NewRegistry()
	ipcEmit(ipcEvent{Event: "ready"})
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 65536), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var c ipcCommand
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			ipcEmit(ipcEvent{Event: "action_error", Error: err.Error()})
			continue
		}
		id := c.ID
		report := func(err error) { ipcEmit(ipcEvent{Event: "action_error", ID: id, Error: err.Error()}) }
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
			ipcEmit(ipcEvent{Event: "pong"})
		case "quit":
			return
		case "spawn":
			if c.Protocol == 0 {
				c.Protocol = 763
			}
			if x != nil || id == "" || c.MoveHz < 0 || c.MoveHz > 20 {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, Error: "重复或无效的 ID 或频率"})
				continue
			}
			b := newIPCBot(c, shared)
			b.OnDisconnect = func(reason string) { ipcEmit(ipcEvent{Event: "disconnected", ID: id, Reason: reason}) }
			if err := b.Connect(c.Addr); err != nil {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, Error: err.Error()})
				continue
			}
			x = &ipcBot{b: b, done: make(chan struct{})}
			bots[id] = x
			ipcEmit(ipcEvent{Event: "connected", ID: id})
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
		ipcEmit(ipcEvent{Event: "action_error", Error: err.Error()})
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
		ipcEmit(ipcEvent{Event: "behavior_changed", ID: c.ID})
		return nil
	case "chat":
		return b.Chat(c.Message)
	case "command":
		return b.Command(c.Text)
	case "move":
		return b.SendPosition(c.X, c.Y, c.Z)
	case "look_move":
		return b.SendPositionLook(c.X, c.Y, c.Z, c.Yaw, c.Pitch)
	case "use_item":
		return b.UseHand(c.Hand)
	case "attack":
		return b.Attack(c.Entity)
	case "dig":
		if c.Face < 0 || c.Face > 5 || !(point{c.X, c.Y, c.Z}).valid() {
			return fmt.Errorf("无效的方块面或坐标")
		}
		return b.DigUntilBreak(c.XI(), c.YI(), c.ZI(), c.Face, 0)
	case "switch_item":
		return b.SetHeldItem(c.Slot)
	case "look", "jump", "swing", "respawn", "close_window", "interact_entity":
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

// 坐标整型化辅助（dig 等需要 int32 坐标）。
func (c ipcCommand) XI() int32 { return int32(c.X) }
func (c ipcCommand) YI() int32 { return int32(c.Y) }
func (c ipcCommand) ZI() int32 { return int32(c.Z) }
