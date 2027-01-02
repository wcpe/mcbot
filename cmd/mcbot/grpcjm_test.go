package main

// gRPC bot-worker 服务模式端到端测试：unix socket 真实监听+真实客户端拨号，
// 断言事件流首消息为 worker-ready、CreateBots 准入回执、bot-state 收敛——
// 需要可用的真实 MC 服务器时走 live 验证（环境变量 MCBOT_LIVE_HOST 驱动），
// 默认仅做契约面（握手、回执和失败原因）断言。

import (
	"unicode/utf8"

	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	botworkerpb "github.com/wcpe/JianManager/proto/botworkerpb"
	gamepb "github.com/wcpe/mcbot/internal/botgamepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"slices"
)

// dialGRPCWorker 起服务+拨号，返回客户端与清理函数。
func dialGRPCWorker(t *testing.T) (botworkerpb.BotWorkerServiceClient, func()) {
	t.Helper()
	worker, _, closeWorker := dialGRPCServices(t)
	return worker, closeWorker
}

func dialGRPCServices(t *testing.T) (botworkerpb.BotWorkerServiceClient, gamepb.BotGameServiceClient, func()) {
	t.Helper()
	dir := t.TempDir()
	sock := filepath.Join(dir, "test.sock")
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("unix 监听失败: %v", err)
	}
	sink := newGRPCSink()
	rt := newJMRuntime(1, sink)
	sink.rt = rt
	server := grpc.NewServer()
	botworkerpb.RegisterBotWorkerServiceServer(server, &botWorkerServer{rt: rt})
	registerGameService(server, rt)
	go func() { _ = server.Serve(lis) }()

	conn, err := grpc.NewClient("unix:"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("拨号失败: %v", err)
	}
	return botworkerpb.NewBotWorkerServiceClient(conn), gamepb.NewBotGameServiceClient(conn), func() {
		conn.Close()
		server.Stop()
		rt.shutdown()
	}
}

// TestGRPCWorkerReadyFirst 事件流首消息必须是 worker-ready（契约硬语义）。
func TestGRPCWorkerReadyFirst(t *testing.T) {
	client, cleanup := dialGRPCWorker(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := client.StreamEvents(ctx, &botworkerpb.StreamEventsRequest{})
	if err != nil {
		t.Fatalf("StreamEvents 建立失败: %v", err)
	}
	evt, err := stream.Recv()
	if err != nil {
		t.Fatalf("首消息接收失败: %v", err)
	}
	ready := evt.GetWorkerReady()
	if ready == nil {
		t.Fatalf("首消息不是 worker-ready: %T", evt.Payload)
	}
	if ready.WorkerEpoch == "" || ready.MaxBots <= 0 {
		t.Fatalf("worker-ready 字段缺失: %+v", ready)
	}
	features := ready.Features
	if !slices.Contains(features, "fleet-v1") || !slices.Contains(features, "scenario-v2") {
		t.Fatalf("features 不含 fleet-v1: %v", features)
	}
}

// TestGRPCCreateAndStopAdmission unary 回执准入语义：accepted/skipped 逐项类型化。
func TestGRPCCreateAndStopAdmission(t *testing.T) {
	client, cleanup := dialGRPCWorker(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 不可达地址——准入仍应 accepted（连接异步失败走事件，正是契约语义）
	resp, err := client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: "b1",
		Bots: []*botworkerpb.BotConfig{{
			Id: "t1", Name: "t1", Host: "127.0.0.1", Port: 1, Username: "t1",
			Version: "1.21.11", Auth: "offline", SessionId: "s1", Generation: 1, ConfigHash: "h1",
		}},
	})
	if err != nil {
		t.Fatalf("CreateBots 调用失败: %v", err)
	}
	if len(resp.Results) != 1 || !resp.Results[0].Accepted || resp.Results[0].Skipped {
		t.Fatalf("准入回执错误: %+v", resp.Results)
	}
	// 重复 id——duplicate skipped
	resp2, err := client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: "b2",
		Bots: []*botworkerpb.BotConfig{{
			Id: "t1", Name: "t1", Host: "127.0.0.1", Port: 1, Username: "t1",
			Version: "1.21.11", Auth: "offline", SessionId: "s1", Generation: 1, ConfigHash: "h1",
		}},
	})
	if err != nil {
		t.Fatalf("CreateBots 二次调用失败: %v", err)
	}
	if len(resp2.Results) != 1 || resp2.Results[0].Accepted || !resp2.Results[0].Skipped || resp2.Results[0].ErrorCode != "DUPLICATE_ID" {
		t.Fatalf("重复准入门禁失效: %+v", resp2.Results)
	}
	// 停止
	stopResp, err := client.StopBots(ctx, &botworkerpb.StopBotsRequest{BotIds: []string{"t1"}})
	if err != nil {
		t.Fatalf("StopBots 调用失败: %v", err)
	}
	if len(stopResp.Results) != 1 || !stopResp.Results[0].Accepted {
		t.Fatalf("停止回执错误: %+v", stopResp.Results)
	}
	// 快照应已为空
	snap, err := client.GetFleetSnapshot(ctx, &botworkerpb.GetFleetSnapshotRequest{})
	if err != nil {
		t.Fatalf("GetFleetSnapshot 失败: %v", err)
	}
	if len(snap.Bots) != 0 {
		t.Fatalf("停止后快照非空: %d", len(snap.Bots))
	}
}

func TestGRPCRejectedRequests(t *testing.T) {
	client, cleanup := dialGRPCWorker(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sig, err := client.SignalActions(ctx, &botworkerpb.SignalActionsRequest{Signals: []*botworkerpb.ActionSignal{{SignalId: "sig"}}})
	if err != nil || len(sig.Results) != 1 || sig.Results[0].Accepted || sig.Results[0].ErrorCode != "ephemeral_unavailable" {
		t.Fatalf("信号未正确拒绝: %v %v", sig, err)
	}
	expired, err := client.ApplyCommandSchedules(ctx, &botworkerpb.ApplyCommandSchedulesRequest{Items: []*botworkerpb.CommandScheduleItem{{ScheduleRunId: "bad"}}})
	if err != nil || len(expired.Results) != 1 || expired.Results[0].Accepted || expired.Results[0].ErrorCode != "COMMAND_DEADLINE_EXCEEDED" {
		t.Fatalf("过期计划应先报 deadline 越界: %v %v", expired, err)
	}
	plan, err := client.ApplyCommandSchedules(ctx, &botworkerpb.ApplyCommandSchedulesRequest{Items: []*botworkerpb.CommandScheduleItem{{
		ScheduleRunId: "bad", RunDeadlineUnixMs: time.Now().Add(time.Minute).UnixMilli(),
	}}})
	if err != nil || len(plan.Results) != 1 || plan.Results[0].Accepted || plan.Results[0].ErrorCode != "COMMAND_ARGUMENT_INVALID" {
		t.Fatalf("错误计划未正确拒绝: %v %v", plan, err)
	}
	set, err := client.SetBehavior(ctx, &botworkerpb.SetBehaviorRequest{BotId: "missing", Behavior: "wander"})
	if err != nil || set.Accepted || set.Error == "" {
		t.Fatalf("不存在的机器人仍可切换行为: %v %v", set, err)
	}
	script, err := client.RunScript(ctx, &botworkerpb.RunScriptRequest{ScriptId: "bad"})
	if err != nil || script.Accepted || script.Error == "" {
		t.Fatalf("空脚本未拒绝: %v %v", script, err)
	}
}

// TestGRPCLiveBotConverges 真机：bot 真实进服后事件流应见 connected 迁移。
// 需 MCBOT_LIVE_HOST=host:port（跳过则无真机环境）。
func TestGRPCLiveBotConverges(t *testing.T) {
	addr := os.Getenv("MCBOT_LIVE_HOST")
	if addr == "" {
		t.Skip("无 MCBOT_LIVE_HOST 真机环境")
	}
	host, portStr, _ := net.SplitHostPort(addr)
	port, err := strconv.Atoi(portStr)
	if err != nil {
		port = 25565
	}
	client, cleanup := dialGRPCWorker(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := client.StreamEvents(ctx, &botworkerpb.StreamEventsRequest{})
	if err != nil {
		t.Fatalf("StreamEvents 失败: %v", err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("worker-ready 缺失: %v", err)
	}
	_, err = client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: "live1",
		Bots: []*botworkerpb.BotConfig{{
			Id: "live1", Name: "livebot1", Host: host, Port: int32(port), Username: "grpcbot1",
			Version: os.Getenv("MCBOT_LIVE_VERSION"), Auth: "offline", SessionId: "ls1", Generation: 1, ConfigHash: "lh1",
		}},
	})
	if err != nil {
		t.Fatalf("CreateBots 失败: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		evt, err := stream.Recv()
		if err != nil {
			t.Fatalf("事件流中断: %v", err)
		}
		if st := evt.GetBotState(); st != nil {
			for _, b := range st.Bots {
				if b.Id == "live1" && b.Status == botworkerpb.BotStatus_BOT_STATUS_CONNECTED {
					if b.ConfigHash != "lh1" {
						t.Fatalf("configHash 未回显: %q", b.ConfigHash)
					}
					return // PASS
				}
			}
		}
	}
	t.Fatal("超时未见 connected 迁移")
}

func TestGRPCInvalidUTF8DoesNotKillStream(t *testing.T) {
	// 压缩边界截断的断开原因串携半枚多字节序列——proto marshaling 遇非法 UTF-8
	// 直接报错杀流（流断即 child 不健康=全场屠杀的规模化实证事故），净化后必须存活。
	dirty := "登录失败: 服务器在登录阶段断开连接: \xc3\x28bad"
	if got := validUTF8(dirty); !utf8.ValidString(got) {
		t.Fatalf("净化后仍非法: %q", got)
	}
	snap := &jmSnapshot{ID: "b1", Status: "disconnected", LastError: dirty, ErrorCode: "CONNECT_FAILED"}
	out := snapshotToProto(snap)
	if !utf8.ValidString(out.LastError) {
		t.Fatalf("snapshot LastError 未净化: %q", out.LastError)
	}
	r := itemResultToProto(jmItemResult{BotID: "b1", Status: "error", Error: dirty})
	if !utf8.ValidString(r.Error) {
		t.Fatalf("itemResult Error 未净化: %q", r.Error)
	}
}

// TestGRPCCreateBotsMapsTarget gRPC CreateBots 必须把 target 透传到行为计划：
// follow 缺 target 会以 INVALID_CONFIG 拒绝，带 target 才允许准入。
func TestGRPCCreateBotsMapsTarget(t *testing.T) {
	client, cleanup := dialGRPCWorker(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: "target-batch",
		Bots: []*botworkerpb.BotConfig{{
			Id: "target-1", Name: "target-1", Host: "127.0.0.1", Port: 1, Username: "target-1",
			Version: "1.21.11", Auth: "offline", Behavior: "follow", Target: "Steve",
			SessionId: "s1", Generation: 1, ConfigHash: "h1",
		}},
	})
	if err != nil {
		t.Fatalf("CreateBots 调用失败: %v", err)
	}
	if len(resp.Results) != 1 || !resp.Results[0].Accepted || resp.Results[0].Skipped {
		t.Fatalf("带 target 的 follow 行为被错误拒绝: %+v", resp.Results)
	}
	denied, err := client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: "target-batch-2",
		Bots: []*botworkerpb.BotConfig{{
			Id: "target-2", Name: "target-2", Host: "127.0.0.1", Port: 1, Username: "target-2",
			Version: "1.21.11", Auth: "offline", Behavior: "follow",
			SessionId: "s1", Generation: 1, ConfigHash: "h1",
		}},
	})
	if err != nil {
		t.Fatalf("CreateBots 对照调用失败: %v", err)
	}
	if len(denied.Results) != 1 || denied.Results[0].Accepted || denied.Results[0].ErrorCode != "INVALID_CONFIG" {
		t.Fatalf("缺 target 的 follow 应被 INVALID_CONFIG 拒绝: %+v", denied.Results)
	}
}
