package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	worker "github.com/wcpe/JianManager/proto/botworkerpb"
	"github.com/wcpe/mcbot/bot"
	pb "github.com/wcpe/mcbot/internal/botgamepb"
	"github.com/wcpe/mcproto/version"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestGameControlWire(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	server := grpc.NewServer()
	registerGameService(server, rt)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(lis) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///game", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cli := pb.NewBotGameServiceClient(conn)
	cfg := jmBotConfig{ID: "solo", Username: "Test", Name: "Test", Version: "1.20.1", Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
	if items := rt.createBots([]jmBotConfig{cfg}); len(items) != 1 || !items[0].Accepted {
		t.Fatalf("未准入: %+v", items)
	}
	peer := (&batchFixture{ln: ln}).accept(t)
	defer peer.Close()
	peer.spawn(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := reg.PacketID("play", "toClient", "window_items")
	if !ok {
		t.Fatal("缺少窗口包")
	}
	// 玩家物品栏窗口，状态 7，首槽为物品 1 × 3，其他槽为空。
	lifecycleWrite(t, peer, append([]byte{byte(id), 0, 7, 46, 1, 1, 3, 0}, make([]byte, 46)...))
	lifecycleWrite(t, peer, systemSample(763, "OK-42", false))
	messageFence(t, peer, 763)
	var snap *pb.GameSnapshot
	for ctx.Err() == nil {
		snap, err = cli.Snapshot(ctx, &pb.GameTarget{BotId: "solo"})
		if err == nil && snap.Ready {
			break
		}
		time.Sleep(time.Millisecond * 10)
	}
	if err != nil || snap == nil || snap.Connection == "" || !snap.Physics || snap.Side != 17 || len(snap.Ground) != 289 || len(snap.Messages) != 1 || snap.Messages[0].Text != "OK-42" {
		t.Fatalf("状态或消息未同步: %+v %v", snap, err)
	}
	if snap.Inventory == nil || snap.Inventory.StateId != 7 || snap.Inventory.Size != 46 || len(snap.Inventory.Slots) != 1 || snap.Inventory.Slots[0].ItemId != 1 || snap.Inventory.Slots[0].Count != 3 {
		t.Fatalf("物品同步错误 %+v", snap.Inventory)
	}
	action := &pb.GameAction{BotId: "solo", Action: "switch_item", Slot: 5, Connection: "stale", SpawnRound: snap.SpawnRound}
	if _, err = cli.Act(ctx, action); err == nil {
		t.Fatal("旧连接不得操作")
	}
	action.Connection = snap.Connection
	action.SpawnRound++
	if _, err = cli.Act(ctx, action); err == nil {
		t.Fatal("旧世界不得操作")
	}
	action.SpawnRound = snap.SpawnRound
	if _, err = cli.Act(ctx, action); err != nil {
		t.Fatal(err)
	}
	for {
		f := configFrame(t, peer.r)
		if len(f) == 0 {
			t.Fatal("对端没有收到切换")
		}
		if f[0] != 0x28 {
			continue
		}
		if !bytes.Equal(f, []byte{0x28, 0, 5}) {
			t.Fatalf("错误快捷栏 %x", f)
		}
		break
	}
	// 服务端可以纠正客户端请求的快捷栏，面板应显示最后收到的选中槽。
	selected, ok := reg.PacketID("play", "toClient", "held_item_slot")
	if !ok {
		t.Fatal("缺少服务端选中槽包")
	}
	lifecycleWrite(t, peer, []byte{byte(selected), 3})
	messageFence(t, peer, 763)
	after, err := cli.Snapshot(ctx, &pb.GameTarget{BotId: "solo"})
	if err != nil || after.GetSelectedSlot() != 3 {
		t.Fatalf("服务端纠正后选中槽为 %d，期望 3，错误 %v", after.GetSelectedSlot(), err)
	}
	action.Action = "click_slot"
	action.StateId = 6
	if _, err = cli.Act(ctx, action); err == nil {
		t.Fatal("过期的窗口状态不能点击")
	}
	action.StateId = 7
	if _, err = cli.Act(ctx, action); err != nil {
		t.Fatal(err)
	}
	click, ok := reg.PacketID("play", "toServer", "window_click")
	if !ok {
		t.Fatal("缺少点击包")
	}
	for {
		f := configFrame(t, peer.r)
		if len(f) == 0 {
			t.Fatal("对端没有收到点击")
		}
		if f[0] != byte(click) {
			continue
		}
		if !bytes.HasPrefix(f, []byte{byte(click), 0, 7, 0, 5, 0}) {
			t.Fatalf("点击窗口、版本或槽位错误 %x", f)
		}
		break
	}
	rt.stopBots([]string{"solo"})
	if _, err = cli.Snapshot(ctx, &pb.GameTarget{BotId: "solo"}); err == nil {
		t.Fatal("已关闭连接仍可访问")
	}
}

func TestGameControlRejectsUnsafeBounds(t *testing.T) {
	b := &bot.Bot{}
	for _, a := range []*pb.GameAction{{Action: "switch_item", Slot: 9}, {Action: "click_slot", Slot: -999}, {Action: "respawn"}, {Action: "attack", EntityId: 44}, {Action: "dig", X: 20}, {Action: "look", Pitch: 93}, {Action: "move"}} {
		if _, err := gameRequest(b, bot.State{}, a); err == nil {
			t.Errorf("未拒绝 %s", a.Action)
		}
	}
}

// 独立机器人从 Worker 服务创建，跨服务读取真实出生轮次及背包，再用本轮唯一消息核对服务端下行。
func TestGRPCLiveGameControl(t *testing.T) {
	nonce := os.Getenv("MCBOT_LIVE_GAME_NONCE")
	if nonce == "" {
		t.Skip("未指定本地真服游戏交互回执")
	}
	host, portText, err := net.SplitHostPort(os.Getenv("MCBOT_LIVE_HOST"))
	port, parseErr := strconv.ParseUint(portText, 10, 16)
	if err != nil || parseErr != nil || port == 0 || !net.ParseIP(host).IsLoopback() || !regexp.MustCompile("^[a-f0-9]{16}$").MatchString(nonce) {
		t.Fatal("需要本机回环真服和本轮标识")
	}
	w, game, closeWorker := dialGRPCServices(t)
	defer closeWorker()
	ctx, cancel := context.WithTimeout(t.Context(), 22*time.Second)
	defer cancel()
	target := &pb.GameTarget{BotId: "solo"}
	_, err = w.CreateBots(ctx, &worker.CreateBotsRequest{BatchId: "game", Bots: []*worker.BotConfig{{
		Id: target.BotId, Name: "GameProbe", Username: "GameProbe", Host: host, Port: int32(port), Auth: "offline", Version: os.Getenv("MCBOT_LIVE_VERSION"),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	var snap *pb.GameSnapshot
	for ctx.Err() == nil {
		snap, err = game.Snapshot(ctx, target)
		if err == nil && snap.Ready && snap.Inventory != nil && snap.Dimension != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || snap == nil || !snap.Ready || !snap.Physics || snap.Connection == "" || snap.SpawnRound != 1 || snap.Inventory == nil || snap.Inventory.Size < 45 || len(snap.Ground) != 289 || snap.Dimension == "" {
		t.Fatalf("独立机器人世界、物理或背包未就绪 %v", err)
	}
	action := &pb.GameAction{BotId: target.BotId, Connection: snap.Connection, SpawnRound: snap.SpawnRound + 1, Action: "chat", Text: "gamecheck-" + nonce}
	if _, err = game.Act(ctx, action); status.Code(err) != codes.Aborted {
		t.Fatalf("错误世界轮次未拒绝 %v", err)
	}
	action.SpawnRound = snap.SpawnRound
	receipt, err := game.Act(ctx, action)
	if err != nil || !receipt.Accepted || receipt.Action != "chat" {
		t.Fatalf("独立机器人发送失败 %v", err)
	}
	for ctx.Err() == nil {
		after, err := game.Snapshot(ctx, target)
		if err != nil || after.Connection != snap.Connection || after.SpawnRound != snap.SpawnRound {
			t.Fatalf("机器人连接或世界发生变化 %v", err)
		}
		for _, m := range after.Messages {
			if m.Cursor > receipt.MessageCursor && strings.Contains(m.Text, action.Text) {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("消息游标未收到本轮下行")
}

func TestGameActionOffhandPreflight(t *testing.T) {
	for _, p := range []int32{4, 5, 47, 107, 763, 779} {
		b := &bot.Bot{Protocol: p}
		_, err := gameRequest(b, bot.State{}, &pb.GameAction{Action: "use_item", Hand: 1})
		if p < 107 && status.Code(err) != codes.Unimplemented || p >= 107 && err != nil {
			t.Fatalf("协议 %d 副手预检结果错误：%v", p, err)
		}
		if _, err := gameRequest(b, bot.State{}, &pb.GameAction{Action: "use_item"}); err != nil {
			t.Fatalf("协议 %d 主手预检失败：%v", p, err)
		}
	}
}
