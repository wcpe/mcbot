package main

import (
	"context"
	"crypto/rand"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/wcpe/mcbot/bot"
	pb "github.com/wcpe/mcbot/internal/botgamepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 独立 Bot 才持有交互状态。重连后新建实例，旧窗口、旧消息和待发操作不会迁移。
type gameControl struct {
	connection string
	mu         sync.Mutex
	messages   []*pb.GameMessage
}

func newGameControl() *gameControl {
	return &gameControl{connection: rand.Text()}
}

func (g *gameControl) record(msg bot.ReceivedMessage) {
	text := msg.Text
	if len(text) > 1024 {
		text = strings.ToValidUTF8(text[:1024], "")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.messages) >= 32 {
		g.messages = g.messages[1:]
	}
	g.messages = append(g.messages, &pb.GameMessage{Cursor: uint32(msg.Cursor), Text: text})
}

func (g *gameControl) cursor() uint32 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.messages) == 0 {
		return 0
	}
	return g.messages[len(g.messages)-1].Cursor
}

type gameServer struct {
	pb.UnimplementedBotGameServiceServer
	rt *jmRuntime
}

func registerGameService(server grpc.ServiceRegistrar, rt *jmRuntime) {
	pb.RegisterBotGameServiceServer(server, &gameServer{rt: rt})
}

func (s *gameServer) connected(id string) (*jmBotInstance, error) {
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	i := s.rt.bots[id]
	if i == nil || i.b == nil || i.status != "connected" || i.ctx.Err() != nil {
		return nil, status.Error(codes.FailedPrecondition, "机器人尚未连接")
	}
	if i.game == nil || i.scenario != nil || i.cfg.SessionID != "" || i.cfg.Generation != 0 || i.cfg.ConfigHash != "" {
		return nil, status.Error(codes.PermissionDenied, "压测 Bot 由会话管理")
	}
	return i, nil
}

func gameSlot(slot int32, item bot.InventoryItem) *pb.GameSlot {
	if item.Status == "empty" || item.Status == "unknown" {
		return nil
	}
	id := int32(-1)
	if item.ItemID != nil {
		id = *item.ItemID
	}
	return &pb.GameSlot{Slot: slot, ItemId: id, Count: item.Count}
}

// 仅全量同步后才展示可点击槽位，不能把未知的增量槽误判为空。
func gameWindow(window bot.InventorySnapshot, ok bool) *pb.GameWindow {
	if !ok || !window.Complete || len(window.Slots) > 512 {
		return nil
	}
	out := &pb.GameWindow{Id: window.WindowID, Size: int32(len(window.Slots)), Cursor: gameSlot(-1, window.Cursor)}
	if window.StateID != nil {
		out.StateId = *window.StateID
	}
	for _, s := range window.Slots {
		if item := gameSlot(s.Slot, s.Item); item != nil {
			out.Slots = append(out.Slots, item)
		}
	}
	return out
}

func gameMap(b *bot.Bot, p bot.State, out *pb.GameSnapshot) {
	if !p.PositionKnown {
		return
	}
	if b.World != nil {
		const r = 8
		out.Side = 2*r + 1
		out.Ground = make([]int32, 0, out.Side*out.Side)
		for z := -r; z <= r; z++ {
			for x := -r; x <= r; x++ {
				y, ok := b.World.GroundY(p.X+float64(x), p.Z+float64(z))
				height := int32(math.MinInt32)
				if ok {
					height = int32(y)
				}
				out.Ground = append(out.Ground, height)
			}
		}
	}
	if b.Entities == nil {
		return
	}
	self := b.OwnEntityID()
	b.Entities.Range(func(e *bot.Entity) {
		d := math.Hypot(math.Hypot(e.X-p.X, e.Z-p.Z), e.Y-p.Y)
		if e.ID == self || e.Dead || e.Spectator || d > 48 || math.IsNaN(d) {
			return
		}
		// 只保留最近的 48 个目标，不将完整实体表复制给浏览器。
		at := sort.Search(len(out.Entities), func(n int) bool { return out.Entities[n].Distance >= d })
		if at >= 48 {
			return
		}
		if len(out.Entities) < 48 {
			out.Entities = append(out.Entities, nil)
		}
		copy(out.Entities[at+1:], out.Entities[at:])
		out.Entities[at] = &pb.GameEntity{Id: e.ID, Name: validUTF8(e.Name), Type: e.TypeName, Player: e.IsPlayer, X: e.X, Y: e.Y, Z: e.Z, Distance: d}
	})
}

func recoverGame(err *error) {
	if recover() != nil {
		*err = status.Error(codes.Internal, "本次游戏操作异常，已隔离")
	}
}

func (s *gameServer) Snapshot(ctx context.Context, req *pb.GameTarget) (out *pb.GameSnapshot, err error) {
	defer recoverGame(&err)
	i, err := s.connected(req.GetBotId())
	if err != nil {
		return nil, err
	}
	b := i.b
	p := b.State()
	s.rt.mu.Lock()
	behavior := i.plan.name
	s.rt.mu.Unlock()
	inventory, known := b.Inventory.Snapshot(0)
	out = &pb.GameSnapshot{Connection: i.game.connection, SpawnRound: uint32(p.SpawnRound), Ready: p.Ready, Dimension: p.Dimension, X: p.X, Y: p.Y, Z: p.Z, Yaw: p.Yaw, Pitch: p.Pitch, HealthKnown: p.HealthKnown, Health: p.Health, FoodKnown: p.FoodKnown, Food: int32(p.Food), OnGround: p.OnGround, Behavior: behavior, Physics: b.World != nil, Inventory: gameWindow(inventory, known), SelectedSlot: -1}
	if inventory.SelectedSlot != nil {
		out.SelectedSlot = *inventory.SelectedSlot
	}
	if p.Window > 0 && p.Window <= 255 {
		out.Window = gameWindow(b.Inventory.Snapshot(int32(p.Window)))
	}
	gameMap(b, p, out)
	i.game.mu.Lock()
	out.Messages = append([]*pb.GameMessage(nil), i.game.messages...)
	i.game.mu.Unlock()
	if b.State().SpawnRound != p.SpawnRound {
		return nil, status.Error(codes.Aborted, "世界切换中，请刷新")
	}
	return out, ctx.Err()
}

func gameRequest(b *bot.Bot, p bot.State, r *pb.GameAction) (bot.ActionRequest, error) {
	invalid := func(msg string) (bot.ActionRequest, error) {
		return bot.ActionRequest{}, status.Error(codes.InvalidArgument, msg)
	}
	switch r.Action {
	case "move_to", "look", "use_item", "respawn", "switch_item", "attack", "interact_entity", "dig", "place", "interact", "close_window", "click_slot":
	default:
		return invalid("不支持的游戏动作")
	}
	if r.Slot < 0 || r.Slot > 511 || r.Button < 0 || r.Button > 1 || r.WindowId < 0 || r.WindowId > 255 || r.DurationMs < 0 || r.DurationMs > 2500 {
		return invalid("槽位、窗口、按键或动作时长无效")
	}
	switch r.Action {
	case "close_window", "click_slot":
		if p.Window != int(r.WindowId) {
			return invalid("窗口已切换，请刷新")
		}
		if r.Action == "click_slot" {
			w := gameWindow(b.Inventory.Snapshot(r.WindowId))
			if w == nil || w.StateId != r.StateId || r.Slot >= w.Size {
				return invalid("窗口内容已更改或槽位无效")
			}
		} else if p.Window == 0 {
			return invalid("没有可关闭的容器")
		}
	case "dig", "place", "interact":
		if math.Hypot(math.Hypot(r.X+.5-p.X, r.Z+.5-p.Z), r.Y+.5-p.Y-1.6) > 5 {
			return invalid("方块超出交互距离")
		}
	case "interact_entity", "attack":
		if b.Entities == nil {
			return invalid("实体不可见")
		}
		e, ok := b.Entities.Get(r.EntityId)
		if !ok || e.Dead || e.Spectator || math.Hypot(math.Hypot(e.X-p.X, e.Z-p.Z), e.Y-p.Y) > 4 {
			return invalid("目标不存在或超出范围")
		}
		if r.Action == "attack" && e.IsPlayer {
			return invalid("仅允许攻击非玩家实体")
		}
	case "respawn":
		if !p.HealthKnown || p.Health > 0 {
			return invalid("尚未确认死亡")
		}
	case "move_to":
		if r.Radius < 0 || r.Radius > 8 {
			return invalid("移动半径无效")
		}
	}
	a := bot.ActionRequest{Kind: r.Action, X: r.X, Y: r.Y, Z: r.Z, Yaw: r.Yaw, Pitch: r.Pitch, Hand: r.Hand, Face: r.Face, Slot: int16(r.Slot), WindowID: uint8(r.WindowId), Button: int8(r.Button), EntityID: r.EntityId, Radius: r.Radius, DurationMS: int64(r.DurationMs), Sprint: r.Sprint}
	if err := a.Validate(); err != nil {
		return invalid(err.Error())
	}
	if err := a.CheckProtocol(b.Protocol); err != nil {
		return bot.ActionRequest{}, status.Error(codes.Unimplemented, err.Error())
	}
	return a, nil
}

func (s *gameServer) Act(ctx context.Context, r *pb.GameAction) (out *pb.GameReceipt, err error) {
	defer recoverGame(&err)
	i, err := s.connected(r.GetBotId())
	if err != nil {
		return nil, err
	}
	if !i.ctl.TryLock() {
		return nil, status.Error(codes.ResourceExhausted, "正在执行其他动作")
	}
	defer i.ctl.Unlock()
	s.rt.mu.Lock()
	busy := s.rt.bots[r.BotId] != i || i.script != nil || i.ctx.Err() != nil || i.plan.name != "idle"
	s.rt.mu.Unlock()
	if busy {
		return nil, status.Error(codes.FailedPrecondition, "请先停止脚本并切换为空闲行为")
	}
	b := i.b
	p := b.State()
	if r.Connection != i.game.connection || r.SpawnRound != uint32(p.SpawnRound) {
		return nil, status.Error(codes.Aborted, "连接或世界已切换，请刷新")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !p.Ready && r.Action != "respawn" && r.Action != "stop" {
		return nil, status.Error(codes.FailedPrecondition, "正在切换世界")
	}
	cursor := i.game.cursor()
	switch r.Action {
	case "stop":
		b.StopMoving()
	case "jump":
		if !b.Jump() {
			return nil, status.Error(codes.FailedPrecondition, "跳跃需要物理模拟并已着地")
		}
	case "chat", "command":
		if !utf8.ValidString(r.Text) || strings.TrimSpace(r.Text) == "" || utf8.RuneCountInString(r.Text) > 256 || strings.ContainsAny(r.Text, "\x00\r\n") {
			return nil, status.Error(codes.InvalidArgument, "命令或聊天内容无效")
		}
		if r.Action == "command" {
			err = b.Command(r.Text)
		} else if strings.HasPrefix(r.Text, "/") {
			return nil, status.Error(codes.InvalidArgument, "请使用命令动作")
		} else {
			err = b.Chat(r.Text)
		}
	default:
		a, e := gameRequest(b, p, r)
		if e != nil {
			return nil, e
		}
		err = b.ExecuteAction(ctx, a)
	}
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, validUTF8(err.Error()))
	}
	return &pb.GameReceipt{Action: r.Action, Accepted: true, MessageCursor: cursor}, nil
}
