package main

// JianManager bot-worker gRPC 传输层（ADR-077 一等契约轨）：
// 实现 proto/botworker.proto BotWorkerService——unix socket 服务端，
// 复用 ipcjm.go 传输无关核心，事件经有界队列广播到 StreamEvents 单流。
//
// 契约语义（对齐 JianManager docs/specs/botworker-grpc/spec.md）：
//   - 事件流首消息必须是 worker-ready；event_seq 进程级单调
//   - unary 响应只代表 admission，连接/执行结果只经事件流
//   - 编排面未实现一律 UNIMPLEMENTED——类型化显式信号不静默
//   - 事件发送有界队列+溢出丢弃计数（droppedEvents heartbeat 上报）

import (
	"strings"
	"context"
	"encoding/json"
	"net"
	"os"
	"sync"
	"sync/atomic"

	botworkerpb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// eventQueueSize 单流事件有界队列长度——溢出即丢（收敛不依赖逐事件到达）。
const eventQueueSize = 1024

// grpcSink gRPC 事件汇：语义事件转 proto 信封广播到全部订阅流。
type grpcSink struct {
	mu       sync.Mutex
	streams  map[uint64]*grpcStreamClient
	nextID   uint64
	eventSeq atomic.Int64
	dropped  atomic.Int64
	rt       *jmRuntime // worker-ready 重建需要 epoch/maxBots 等（注册时注入）
}

type grpcStreamClient struct {
	queue chan *botworkerpb.BotWorkerEvent
	done  chan struct{}
}

func newGRPCSink() *grpcSink {
	return &grpcSink{streams: map[uint64]*grpcStreamClient{}}
}

// broadcast 非阻塞分发：溢出丢弃计数（对齐 spec 背压语义）。
func (s *grpcSink) broadcast(evt *botworkerpb.BotWorkerEvent) {
	evt.EventSeq = uint64(s.eventSeq.Add(1))
	s.mu.Lock()
	clients := make([]*grpcStreamClient, 0, len(s.streams))
	for _, c := range s.streams {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		select {
		case c.queue <- evt:
		default:
			s.dropped.Add(1)
		}
	}
}

// register 注册流：worker-ready 必须为首消息——入队先于注册可见。
func (s *grpcSink) register(rt *jmRuntime) *grpcStreamClient {
	c := &grpcStreamClient{
		queue: make(chan *botworkerpb.BotWorkerEvent, eventQueueSize),
		done:  make(chan struct{}),
	}
	ready := &botworkerpb.BotWorkerEvent{
		EventSeq:              uint64(s.eventSeq.Add(1)),
		WorkerEpochGeneration: int64(rt.workerEpochGen),
		Payload: &botworkerpb.BotWorkerEvent_WorkerReady{
			WorkerReady: &botworkerpb.WorkerReadyPayload{
				WorkerEpoch:           rt.workerEpoch,
				WorkerEpochGeneration: int64(rt.workerEpochGen),
				BotWorkerVersion:      botWorkerVersion,
				MaxBots:               int64(rt.maxBots),
				Features:              []string{"fleet-v1"},
				CapacityGeneration:    rt.capacityGen,
			},
		},
	}
	c.queue <- ready
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.streams[id] = c
	s.mu.Unlock()
	return c
}

func (s *grpcSink) unregisterByChan(c *grpcStreamClient) {
	s.mu.Lock()
	for id, sc := range s.streams {
		if sc == c {
			delete(s.streams, id)
			break
		}
	}
	s.mu.Unlock()
}

// ---------- jmEventSink 实现 ----------

func (s *grpcSink) WorkerReady(rt *jmRuntime) {
	// gRPC 轨 worker-ready 由 register 在流建立时首发——进程启动期无流可发，空操作。
}

func (s *grpcSink) Heartbeat(active, connecting int64, rssBytes uint64, capacityGen int64) {
	s.broadcast(&botworkerpb.BotWorkerEvent{
		WorkerEpochGeneration: int64(s.rt.workerEpochGen),
		Payload: &botworkerpb.BotWorkerEvent_Heartbeat{
			Heartbeat: &botworkerpb.HeartbeatPayload{
				ActiveBots:         active,
				ConnectingBots:     connecting,
				RssBytes:           int64(rssBytes),
				EventLoopP95Ms:     0,
				DroppedEvents:      s.dropped.Load(),
				CapacityGeneration: capacityGen,
			},
		},
	})
}

func (s *grpcSink) BotState(snaps []*jmSnapshot) {
	if len(snaps) == 0 {
		return
	}
	bots := make([]*botworkerpb.BotStateSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		bots = append(bots, snapshotToProto(snap))
	}
	s.broadcast(&botworkerpb.BotWorkerEvent{
		WorkerEpochGeneration: int64(s.rt.workerEpochGen),
		Payload:               &botworkerpb.BotWorkerEvent_BotState{BotState: &botworkerpb.BotStatePayload{Bots: bots}},
	})
}

func (s *grpcSink) BotEvent(botID, typ string, data map[string]any) {
	dataJSON, _ := json.Marshal(data)
	s.broadcast(&botworkerpb.BotWorkerEvent{
		WorkerEpochGeneration: int64(s.rt.workerEpochGen),
		Payload: &botworkerpb.BotWorkerEvent_BotEvent{
			BotEvent: &botworkerpb.BotEventPayload{BotId: validUTF8(botID), Type: validUTF8(typ), DataJson: string(dataJSON)},
		},
	})
}

func (s *grpcSink) BotError(errMsg string) {
	s.broadcast(&botworkerpb.BotWorkerEvent{
		WorkerEpochGeneration: int64(s.rt.workerEpochGen),
		Payload: &botworkerpb.BotWorkerEvent_BotError{
			BotError: &botworkerpb.BotErrorPayload{Error: validUTF8(errMsg)},
		},
	})
}

// ---------- proto 转换 ----------

// botStatusToProto 状态字符串→枚举（账本内部仍是字符串，出口类型化）。
func botStatusToProto(status string) botworkerpb.BotStatus {
	switch status {
	case "connecting":
		return botworkerpb.BotStatus_BOT_STATUS_CONNECTING
	case "connected":
		return botworkerpb.BotStatus_BOT_STATUS_CONNECTED
	case "disconnected":
		return botworkerpb.BotStatus_BOT_STATUS_DISCONNECTED
	case "stopping":
		return botworkerpb.BotStatus_BOT_STATUS_STOPPING
	case "stopped":
		return botworkerpb.BotStatus_BOT_STATUS_STOPPED
	case "not_found":
		return botworkerpb.BotStatus_BOT_STATUS_NOT_FOUND
	}
	return botworkerpb.BotStatus_BOT_STATUS_UNSPECIFIED
}


// validUTF8 净化进 proto 的字符串——proto3 string 字段非法 UTF-8 会在 marshaling
// 阶段直接报错并杀死整条事件流（spec 语义：流断即 child 不健康=全场屠杀）。
// 污染源实证：服务端断开原因串在压缩边界截断后携半枚多字节序列。
func validUTF8(s string) string {
	return strings.ToValidUTF8(s, "�")
}

func snapshotToProto(snap *jmSnapshot) *botworkerpb.BotStateSnapshot {
	out := &botworkerpb.BotStateSnapshot{
		Id:                    validUTF8(snap.ID),
		Status:                botStatusToProto(snap.Status),
		Name:                  validUTF8(snap.Name),
		SessionId:             validUTF8(snap.SessionID),
		Generation:            int64(snap.Generation),
		ConfigHash:            validUTF8(snap.ConfigHash),
		WorkerEpoch:           validUTF8(snap.WorkerEpoch),
		WorkerEpochGeneration: int64(snap.WorkerEpochGeneration),
		EventSeq:              uint64(snap.EventSeq),
		ReconnectCount:        int64(snap.ReconnectCount),
		ErrorCode:             validUTF8(snap.ErrorCode),
		LastError:             validUTF8(snap.LastError),
		ObservedAtUnixMs:      snap.ObservedAt,
		Behavior:              validUTF8(snap.Behavior),
	}
	if snap.Position != nil {
		out.Position = &botworkerpb.Vec3{X: snap.Position.X, Y: snap.Position.Y, Z: snap.Position.Z}
	}
	return out
}

func itemResultToProto(r jmItemResult) *botworkerpb.BotItemResult {
	return &botworkerpb.BotItemResult{
		BotId:     validUTF8(r.BotID),
		Accepted:  r.Accepted,
		Skipped:   r.Skipped,
		Status:    validUTF8(r.Status),
		ErrorCode: validUTF8(r.ErrorCode),
		Error:     validUTF8(r.Error),
	}
}

// ---------- 服务实现 ----------

// botWorkerServer BotWorkerService 实现：unary 驱动核心，事件经 sink 广播。
type botWorkerServer struct {
	botworkerpb.UnimplementedBotWorkerServiceServer
	rt *jmRuntime
}

func (s *botWorkerServer) StreamEvents(_ *botworkerpb.StreamEventsRequest, stream grpc.ServerStreamingServer[botworkerpb.BotWorkerEvent]) error {
	sink := s.rt.sink.(*grpcSink)
	client := sink.register(s.rt)
	defer sink.unregisterByChan(client)
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case evt := <-client.queue:
			if err := stream.Send(evt); err != nil {
				return err
			}
		}
	}
}

func (s *botWorkerServer) CreateBots(_ context.Context, req *botworkerpb.CreateBotsRequest) (*botworkerpb.CreateBotsResponse, error) {
	cfgs := make([]jmBotConfig, 0, len(req.Bots))
	for _, pb := range req.Bots {
		cfgs = append(cfgs, jmBotConfig{
			ID:                     pb.Id,
			Name:                   pb.Name,
			Host:                   pb.Host,
			Port:                   int(pb.Port),
			Username:               pb.Username,
			Version:                pb.Version,
			Auth:                   pb.Auth,
			Behavior:               pb.Behavior,
			SessionID:              pb.SessionId,
			Generation:             int(pb.Generation),
			ConfigHash:             pb.ConfigHash,
			ConnectNotBeforeUnixMs: pb.ConnectNotBeforeUnixMs,
		})
	}
	results := s.rt.createBots(cfgs)
	resp := &botworkerpb.CreateBotsResponse{Results: make([]*botworkerpb.BotItemResult, 0, len(results))}
	for _, r := range results {
		resp.Results = append(resp.Results, itemResultToProto(r))
	}
	return resp, nil
}

func (s *botWorkerServer) StopBots(_ context.Context, req *botworkerpb.StopBotsRequest) (*botworkerpb.StopBotsResponse, error) {
	results := s.rt.stopBots(req.BotIds)
	resp := &botworkerpb.StopBotsResponse{Results: make([]*botworkerpb.BotItemResult, 0, len(results))}
	for _, r := range results {
		resp.Results = append(resp.Results, itemResultToProto(r))
	}
	return resp, nil
}

func (s *botWorkerServer) GetFleetSnapshot(_ context.Context, _ *botworkerpb.GetFleetSnapshotRequest) (*botworkerpb.GetFleetSnapshotResponse, error) {
	snaps := s.rt.fleetSnapshot()
	resp := &botworkerpb.GetFleetSnapshotResponse{Bots: make([]*botworkerpb.BotStateSnapshot, 0, len(snaps))}
	for _, snap := range snaps {
		resp.Bots = append(resp.Bots, snapshotToProto(snap))
	}
	return resp, nil
}

func (s *botWorkerServer) SendCommand(_ context.Context, req *botworkerpb.SendCommandRequest) (*botworkerpb.SendCommandResponse, error) {
	if err := s.rt.sendCommand(req.BotId, req.Command); err != nil {
		return &botworkerpb.SendCommandResponse{Accepted: false, Error: err.Error()}, nil
	}
	return &botworkerpb.SendCommandResponse{Accepted: true}, nil
}

func (s *botWorkerServer) SetBehavior(_ context.Context, _ *botworkerpb.SetBehaviorRequest) (*botworkerpb.SetBehaviorResponse, error) {
	return nil, status.Error(codes.Unimplemented, "set-behavior 运行中切换暂未支持（创建时 behavior 字段生效）")
}

func (s *botWorkerServer) SignalActions(_ context.Context, _ *botworkerpb.SignalActionsRequest) (*botworkerpb.SignalActionsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: signal-actions")
}

func (s *botWorkerServer) ApplyCommandSchedules(_ context.Context, _ *botworkerpb.ApplyCommandSchedulesRequest) (*botworkerpb.ApplyCommandSchedulesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: command-schedule")
}

func (s *botWorkerServer) ReleaseCommandSchedules(_ context.Context, _ *botworkerpb.ReleaseCommandSchedulesRequest) (*botworkerpb.ReleaseCommandSchedulesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: command-schedule-release")
}

func (s *botWorkerServer) CancelCommandSchedules(_ context.Context, _ *botworkerpb.CancelCommandSchedulesRequest) (*botworkerpb.CancelCommandSchedulesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: command-schedule-cancel")
}

func (s *botWorkerServer) RunScript(_ context.Context, _ *botworkerpb.RunScriptRequest) (*botworkerpb.RunScriptResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: run-script")
}

func (s *botWorkerServer) StopScript(_ context.Context, _ *botworkerpb.StopScriptRequest) (*botworkerpb.StopScriptResponse, error) {
	return nil, status.Error(codes.Unimplemented, "场景编排面暂未实现: stop-script")
}

// runJMGRPC gRPC 服务模式入口：unix socket 监听 + 事件循环。
func runJMGRPC(workerEpochGen int, socketPath string) {
	// 陈旧 socket 清理（worker 每代生成唯一路径，防御性处理）
	_ = os.Remove(socketPath)
	lis, err := net.Listen("unix", socketPath)
	if err != nil {
		_, _ = os.Stderr.WriteString("gRPC socket 监听失败: " + err.Error() + "\n")
		os.Exit(1)
	}
	sink := newGRPCSink()
	rt := newJMRuntime(workerEpochGen, sink)
	sink.rt = rt
	stop := make(chan struct{})
	go rt.heartbeatLoop(stop)
	go rt.stateLoop(stop)

	server := grpc.NewServer()
	botworkerpb.RegisterBotWorkerServiceServer(server, &botWorkerServer{rt: rt})
	// stdout/stderr 已解放（ADR-077 红利）：运行日志可自由输出
	_, _ = os.Stderr.WriteString("mcbot gRPC bot-worker 就绪: "+socketPath+"\n")
	if err := server.Serve(lis); err != nil {
		_, _ = os.Stderr.WriteString("gRPC 服务退出: " + err.Error() + "\n")
		os.Exit(1)
	}
}
