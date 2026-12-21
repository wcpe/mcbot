package main

import (
	"bufio"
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
//   {"cmd":"behave","id":"b1","role":"combat","move_hz":10}  ← 启动编排行为角色(wander/combat/digger/chatter)，幂等每 bot 一次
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
	Cmd      string  `json:"cmd"`
	ID       string  `json:"id"`
	Addr     string  `json:"addr"`
	Protocol int32   `json:"protocol"`
	Username string  `json:"username"`
	Message  string  `json:"message"`
	Text     string  `json:"text"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Z        float64 `json:"z"`
	Yaw      float32 `json:"yaw"`
	Pitch    float32 `json:"pitch"`
	Hand     int32   `json:"hand"`
	Entity   int32   `json:"entity"`
	Face     int8    `json:"face"`
	Slot     int16   `json:"slot"`
	Role     string  `json:"role"`
	MoveHz   int     `json:"move_hz"`
	Target   string  `json:"target"`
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

// runIPC IPC 主循环：阻塞直到 quit 或 stdin 关闭。
func runIPC() {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	// 行输出走 fmt.Println 直接到 stdout——bufio 包装仅未来批量优化余量
	_ = out

	bots := map[string]*bot.Bot{}
	behaveRoles := map[string]string{}
	behaveSeed := 0
	shared := version.NewRegistry()
	ipcEmit(ipcEvent{Event: "ready"})

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 65536), 65536)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		var c ipcCommand
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			ipcEmit(ipcEvent{Event: "action_error", Error: "命令解析失败: " + err.Error()})
			continue
		}
		switch c.Cmd {
		case "ping":
			ipcEmit(ipcEvent{Event: "pong"})
		case "spawn":
			b := newIPCBot(c, shared)
			// 实体追踪常驻：combat 角色运行时挂载会与服务包读竞态，内存有界故全员预装
			b.Entities = bot.NewEntityTrackerForVersion(c.Protocol)
			id := c.ID
			b.OnDisconnect = func(reason string) {
				ipcEmit(ipcEvent{Event: "disconnected", ID: id, Reason: reason})
			}
			if err := b.Connect(c.Addr); err != nil {
				ipcEmit(ipcEvent{Event: "connect_failed", ID: id, Error: err.Error()})
				continue
			}
			bots[id] = b
			go b.Run()
			ipcEmit(ipcEvent{Event: "connected", ID: id})
		case "chat":
			if b, ok := bots[c.ID]; ok {
				if err := b.Chat(c.Message); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "command":
			if b, ok := bots[c.ID]; ok {
				if err := b.Command(c.Text); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "move":
			if b, ok := bots[c.ID]; ok {
				if err := b.SendPosition(c.X, c.Y, c.Z); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "look_move":
			if b, ok := bots[c.ID]; ok {
				if err := b.SendPositionLook(c.X, c.Y, c.Z, c.Yaw, c.Pitch); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "use_item":
			if b, ok := bots[c.ID]; ok {
				if err := b.UseItem(); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "attack":
			if b, ok := bots[c.ID]; ok {
				if err := b.Attack(c.Entity); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "dig":
			if b, ok := bots[c.ID]; ok {
				if err := b.DigBlock(c.XI(), c.YI(), c.ZI()); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "switch_item":
			if b, ok := bots[c.ID]; ok {
				if err := b.SetHeldItem(c.Slot); err != nil {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: err.Error()})
				}
			}
		case "behave":
			b, ok := bots[c.ID]
			if !ok {
				break
			}
			role := c.Role
			if role == "" {
				role = "wander"
			}
			if prev, dup := behaveRoles[c.ID]; dup {
				if prev != role {
					ipcEmit(ipcEvent{Event: "action_error", ID: c.ID, Error: "行为角色已启动为 " + prev + "，不支持热切换"})
				}
				break
			}
			behaveRoles[c.ID] = role
			behaveSeed++
			seed := behaveSeed
			moveHz := c.MoveHz
			go wander(b, seed, false, moveHz)
			switch role {
			case "combat":
				b.SetCombatHostile(c.Target == "hostile")
				stop := make(chan struct{})
				go func() {
					select {
					case <-b.Spawned():
						b.CombatLoop(stop)
					case <-b.Done():
					}
				}()
				go respawnLoop(b)
			case "digger":
				go respawnLoop(b)
				go digLoop(b, seed)
			case "chatter":
				go chatLoop(b, seed, 30)
			case "hopper":
				go hopLoop(b, seed)
			case "builder":
				go buildLoop(b, seed)
			}
		case "disconnect":
			if b, ok := bots[c.ID]; ok {
				b.Close()
				delete(bots, c.ID)
				delete(behaveRoles, c.ID)
			}
		case "quit":
			for _, b := range bots {
				b.Close()
			}
			return
		}
	}
}

// newIPCBot spawn 装配工厂。高度表世界模型常驻：无 World 则重力物理
// 整条不启动——bot 悬空不落、CollideHorizontal 墙体裁决退化直通，
// 跨维度传送后悬在真实地表之上是原版失真放大器。
func newIPCBot(c ipcCommand, shared *version.Registry) *bot.Bot {
	return &bot.Bot{
		Username:  c.Username,
		Protocol:  c.Protocol,
		SharedReg: shared,
		World:     bot.NewWorldStore(),
	}
}

// 坐标整型化辅助（dig 等需要 int32 坐标）。
func (c ipcCommand) XI() int32 { return int32(c.X) }
func (c ipcCommand) YI() int32 { return int32(c.Y) }
func (c ipcCommand) ZI() int32 { return int32(c.Z) }
