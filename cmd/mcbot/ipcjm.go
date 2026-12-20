package main

// JianManager bot-worker 传输无关核心 + stdin/stdout JSON 行协议传输层。
//
// 架构分层（ADR-077 双轨迁移期）：
//   核心层 jmRuntime：bot 生命周期账本/创建/停止/快照/事件语义——传输无关
//   事件汇 jmEventSink：语义事件类型化出口，两传输层各自实现
//   JSON 传输 jsonSink+runJMIPC：stdin/stdout 行协议（node-ipc 轨，对齐
//     apps/bot-worker/src/ipc/types.ts 契约，字节形态不变）
//   gRPC 传输 grpcSink+runJMGRPC：proto/botworker.proto 一等契约（见 grpcjm.go）
//
// 尚未实现的编排面（command-schedule/signal-actions/run-script 场景编排）
// 两轨一致：JSON 轨回 bot-error，gRPC 轨回 UNIMPLEMENTED——显式不静默。

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/version"
)

// ---------- 类型化契约结构（json tag 对齐 legacy 字节形态） ----------

// jmSnapshot 单 bot 快照（对齐 BotStateSnapshot 冻结字段）。
type jmSnapshot struct {
	ID                    string         `json:"id"`
	Status                string         `json:"status"`
	Name                  string         `json:"name"`
	SessionID             string         `json:"sessionId"`
	Generation            int            `json:"generation"`
	WorkerEpoch           string         `json:"workerEpoch"`
	WorkerEpochGeneration int            `json:"workerEpochGeneration"`
	EventSeq              int64          `json:"eventSeq"`
	ReconnectCount        int            `json:"reconnectCount"`
	ObservedAt            int64          `json:"observedAt"`
	ConfigHash            string         `json:"configHash,omitempty"`
	Behavior              string         `json:"behavior,omitempty"`
	LastError             string         `json:"lastError,omitempty"`
	ErrorCode             string         `json:"errorCode,omitempty"`
	Position              *jmSnapshotPos `json:"position,omitempty"`
}

// jmSnapshotPos 坐标。
type jmSnapshotPos struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// jmItemResult 逐 bot 准入/停止回执。
type jmItemResult struct {
	BotID     string `json:"botId"`
	Accepted  bool   `json:"accepted"`
	Skipped   bool   `json:"skipped"`
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ---------- 事件汇 ----------

// jmEventSink 语义事件类型化出口——传输层实现。
// 方法不得在持锁路径同步重入 runtime（实现侧应异步化或拷贝后发送）。
type jmEventSink interface {
	// WorkerReady 启动握手（maxBots/features/epoch 全在 rt 上）。
	WorkerReady(rt *jmRuntime)
	// Heartbeat 周期容量资源心跳。
	Heartbeat(active, connecting int64, rssBytes uint64, capacityGen int64)
	// BotState bot-state 快照/迁移（单 bot 或批量全量）。
	BotState(snaps []*jmSnapshot)
	// BotEvent 单 bot 事件（spawn/kicked 等）。
	BotEvent(botID, typ string, data map[string]any)
	// BotError 错误诊断事件。
	BotError(errMsg string)
}

// ---------- 核心 ----------

// jmBotInstance 单 bot 运行时账本。
type jmBotInstance struct {
	cfg        jmBotConfig
	b          *bot.Bot
	status     string // connecting/connected/disconnected/stopping
	countedAs  string // 容量计数归属：connecting/active/空（终态出账）——迁移恰好一次
	generation int
	sessionID  string
	eventSeq   int64
	lastError  string
	errorCode  string
	spawnedAt  time.Time
}

// jmBotConfig create-bots 的逐 bot 配置（字段名对齐契约）。
type jmBotConfig struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Host                   string `json:"host"`
	Port                   int    `json:"port"`
	Username               string `json:"username"`
	Version                string `json:"version"`
	Auth                   string `json:"auth"`
	Behavior               string `json:"behavior"`
	SessionID              string `json:"sessionId"`
	Generation             int    `json:"generation"`
	ConfigHash             string `json:"configHash"`
	ConnectNotBeforeUnixMs int64  `json:"connectNotBeforeUnixMs"`
	ConnectNotBefore       int64  `json:"connectNotBefore"`
}

// jmRuntime JM 模式进程级状态（传输无关核心）。
type jmRuntime struct {
	mu             sync.Mutex
	bots           map[string]*jmBotInstance
	workerEpoch    string
	workerEpochGen int
	maxBots        int
	capacityGen    int64
	shared         *version.Registry
	activeBots     atomic.Int64
	connectingBots atomic.Int64
	eventSeq       atomic.Int64
	rampPerSec     int
	createdAt      time.Time
	sink           jmEventSink
}

func newJMRuntime(workerEpochGen int, sink jmEventSink) *jmRuntime {
	maxBots := 500
	if v := os.Getenv("JM_BOT_WORKER_MAX_BOTS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxBots = n
		}
	}
	uuid := make([]byte, 16)
	_, _ = rand.Read(uuid)
	return &jmRuntime{
		bots:           map[string]*jmBotInstance{},
		workerEpoch:    hex.EncodeToString(uuid),
		workerEpochGen: workerEpochGen,
		maxBots:        maxBots,
		capacityGen:    1,
		shared:         version.NewRegistry(),
		rampPerSec:     20,
		createdAt:      time.Now(),
		sink:           sink,
	}
}

// heartbeatLoop 周期容量+资源上报（10s 对齐参考实现）。
func (rt *jmRuntime) heartbeatLoop(stop <-chan struct{}) {
	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tk.C:
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			rt.sink.Heartbeat(rt.activeBots.Load(), rt.connectingBots.Load(), ms.Sys, rt.capacityGen)
		}
	}
}

// stateLoop 周期 bot-state 全量快照上报（10s 对齐参考实现）。
func (rt *jmRuntime) stateLoop(stop <-chan struct{}) {
	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tk.C:
			rt.sink.BotState(rt.fleetSnapshot())
		}
	}
}

// snapshotOf 单 bot 快照。
func (rt *jmRuntime) snapshotOf(inst *jmBotInstance) *jmSnapshot {
	snap := &jmSnapshot{
		ID:                    inst.cfg.ID,
		Status:                inst.status,
		Name:                  inst.cfg.Name,
		SessionID:             inst.sessionID,
		Generation:            inst.generation,
		WorkerEpoch:           rt.workerEpoch,
		WorkerEpochGeneration: rt.workerEpochGen,
		EventSeq:              rt.eventSeq.Add(1),
		ReconnectCount:        0,
		ObservedAt:            time.Now().UnixMilli(),
		ConfigHash:            inst.cfg.ConfigHash,
		Behavior:              inst.cfg.Behavior,
	}
	if inst.lastError != "" {
		snap.LastError = inst.lastError
	}
	if inst.errorCode != "" {
		snap.ErrorCode = inst.errorCode
	}
	if inst.b != nil && inst.status == "connected" {
		x, y, z := inst.b.Position()
		snap.Position = &jmSnapshotPos{X: x, Y: y, Z: z}
	}
	return snap
}

// fleetSnapshot 全量快照（收敛基线）。
func (rt *jmRuntime) fleetSnapshot() []*jmSnapshot {
	rt.mu.Lock()
	bots := make([]*jmSnapshot, 0, len(rt.bots))
	for _, inst := range rt.bots {
		bots = append(bots, rt.snapshotOf(inst))
	}
	rt.mu.Unlock()
	return bots
}

// emitStateTransition 状态迁移立即上报单 bot bot-state——
// 周期快照（10s）只是补充，CP 收敛靠迁移事件驱动（对齐参考实现）。
func (rt *jmRuntime) emitStateTransition(inst *jmBotInstance) {
	rt.sink.BotState([]*jmSnapshot{rt.snapshotOf(inst)})
}

// createBots 批量创建核心逻辑（传输无关）：ramp 限速错峰 + connectNotBefore 门控。
func (rt *jmRuntime) createBots(cfgs []jmBotConfig) []jmItemResult {
	results := make([]jmItemResult, 0, len(cfgs))
	for _, cfg := range cfgs {
		rt.mu.Lock()
		_, dup := rt.bots[cfg.ID]
		inflight := 0
		for _, inst := range rt.bots {
			if inst.status == "connecting" || inst.status == "connected" {
				inflight++
			}
		}
		full := inflight >= rt.maxBots
		if !dup && !full {
			rt.bots[cfg.ID] = &jmBotInstance{
				cfg:        cfg,
				status:     "connecting",
				countedAs:  "connecting",
				generation: cfg.Generation,
				sessionID:  cfg.SessionID,
			}
		}
		rt.mu.Unlock()
		switch {
		case dup:
			results = append(results, jmItemResult{BotID: cfg.ID, Accepted: false, Skipped: true, Status: "duplicate", ErrorCode: "DUPLICATE_ID"})
		case full:
			results = append(results, jmItemResult{BotID: cfg.ID, Accepted: false, Skipped: true, Status: "rejected", ErrorCode: "CAPACITY_FULL", Error: "达到 maxBots 上限"})
		default:
			results = append(results, jmItemResult{BotID: cfg.ID, Accepted: true, Skipped: false, Status: "connecting"})
			rt.connectingBots.Add(1)
			go rt.runBot(cfg)
		}
	}
	return results
}

// stopBots 批量停止核心逻辑（传输无关）。
func (rt *jmRuntime) stopBots(ids []string) []jmItemResult {
	results := make([]jmItemResult, 0, len(ids))
	for _, id := range ids {
		rt.mu.Lock()
		inst, ok := rt.bots[id]
		if ok {
			delete(rt.bots, id)
		}
		rt.mu.Unlock()
		if !ok {
			results = append(results, jmItemResult{BotID: id, Accepted: false, Skipped: true, Status: "already-stopped"})
			continue
		}
		rt.mu.Lock()
		switch inst.countedAs {
		case "active":
			rt.activeBots.Add(-1)
		case "connecting":
			rt.connectingBots.Add(-1)
		}
		inst.countedAs = ""
		rt.mu.Unlock()
		if inst.b != nil {
			inst.b.Close()
		}
		results = append(results, jmItemResult{BotID: id, Accepted: true, Skipped: false, Status: "stopped"})
	}
	releaseMemoryIfIdle(rt)
	return results
}

// releaseMemoryIfIdle fleet 清空后异步归还堆内存——Go runtime 惰性
// 归还 OS 导致大规模压测停止后 RSS 长时间挂高（实测 314MB 滞留），
// 运营者无法分辨是泄漏还是惰性。bot 生命周期本身无泄漏（实证：
// 停止后 goroutine 归零、堆净增回落 97%）——此处只是让 RSS 行为
// 与真实占用对齐。异步执行：GC+FreeOSMemory 有 STW 成本，不得阻塞
// 停止应答链。
func releaseMemoryIfIdle(rt *jmRuntime) {
	rt.mu.Lock()
	empty := len(rt.bots) == 0
	rt.mu.Unlock()
	if !empty {
		return
	}
	go func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()
}

// sendCommand 聊天/命令直发（传输无关）。
func (rt *jmRuntime) sendCommand(botID, command string) error {
	rt.mu.Lock()
	inst, ok := rt.bots[botID]
	rt.mu.Unlock()
	if !ok || inst.b == nil {
		return fmt.Errorf("bot 不存在: %s", botID)
	}
	return inst.b.Chat(command)
}

// runBot 单 bot 生命周期 goroutine：崩溃隔离对齐 CLI 压测面纪律。
func (rt *jmRuntime) runBot(cfg jmBotConfig) {
	defer func() {
		if r := recover(); r != nil {
			rt.botFailed(cfg.ID, "PANIC", fmt.Sprintf("panic 已隔离: %v", r))
		}
	}()
	// connectNotBefore 门控：到时前只登记 connecting
	if ts := cfg.ConnectNotBeforeUnixMs; ts > 0 {
		if d := time.Until(time.UnixMilli(ts)); d > 0 {
			time.Sleep(d)
		}
	} else if ts := cfg.ConnectNotBefore; ts > 0 {
		if d := time.Until(time.UnixMilli(ts)); d > 0 {
			time.Sleep(d)
		}
	}
	username := cfg.Username
	if username == "" {
		username = cfg.Name
	}
	proto := versionToProtocol(cfg.Version)
	b := &bot.Bot{
		Username:  username,
		Protocol:  proto,
		SharedReg: rt.shared,
	}
	rt.mu.Lock()
	if inst, ok := rt.bots[cfg.ID]; ok {
		inst.b = b
	}
	rt.mu.Unlock()

	b.OnSpawn = func() {
		rt.mu.Lock()
		if inst, ok := rt.bots[cfg.ID]; ok && inst.b == b {
			inst.status = "connected"
			inst.eventSeq++
			if inst.countedAs == "connecting" {
				rt.connectingBots.Add(-1)
				rt.activeBots.Add(1)
				inst.countedAs = "active"
			}
		}
		rt.mu.Unlock()
		rt.sink.BotEvent(cfg.ID, "spawn", map[string]any{})
		rt.mu.Lock()
		inst, ok := rt.bots[cfg.ID]
		rt.mu.Unlock()
		if ok {
			rt.emitStateTransition(inst)
		}
	}
	b.OnDisconnect = func(reason string) {
		rt.mu.Lock()
		inst, ok := rt.bots[cfg.ID]
		if !ok {
			// 已不在账本——intentional stop（stop-bots 先删账再 Close），
			// 连接关闭的读错误不是 kick，不发噪音事件
			rt.mu.Unlock()
			return
		}
		wasConnected := inst.status == "connected"
		inst.status = "disconnected"
		inst.eventSeq++
		inst.lastError = reason
		rt.mu.Unlock()
		if wasConnected {
			rt.activeBots.Add(-1)
		} else {
			rt.connectingBots.Add(-1)
		}
		rt.sink.BotEvent(cfg.ID, "kicked", map[string]any{"reason": reason})
		rt.mu.Lock()
		inst2, ok2 := rt.bots[cfg.ID]
		rt.mu.Unlock()
		if ok2 {
			rt.emitStateTransition(inst2)
		}
	}
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	if err := b.Connect(addr); err != nil {
		rt.botFailed(cfg.ID, "CONNECT_FAILED", err.Error())
		return
	}
	go b.Run()
	go rt.wanderIfEnabled(cfg, b)
}

// wanderIfEnabled 行为映射：默认/空行为给拟真游走（压测价值对齐 CLI 面）。
func (rt *jmRuntime) wanderIfEnabled(cfg jmBotConfig, b *bot.Bot) {
	if cfg.Behavior == "idle" || cfg.Behavior == "stay" {
		return
	}
	wander(b, 0, false, 20)
}

func (rt *jmRuntime) botFailed(id, code, msg string) {
	rt.mu.Lock()
	inst, ok := rt.bots[id]
	if !ok {
		rt.mu.Unlock()
		return
	}
	inst.status = "disconnected"
	inst.errorCode = code
	inst.lastError = msg
	inst.eventSeq++
	switch inst.countedAs {
	case "active":
		rt.activeBots.Add(-1)
	case "connecting":
		rt.connectingBots.Add(-1)
	}
	inst.countedAs = ""
	failedBot := inst.b
	rt.mu.Unlock()
	if failedBot != nil {
		failedBot.Close()
	}
	rt.sink.BotEvent(id, "kicked", map[string]any{"reason": msg})
}

// versionToProtocol 版本名→协议号：精确命中 GameVersion 反查，
// 未命中回退 763（1.20.1 最大兼容面）。
func versionToProtocol(name string) int32 {
	for proto, vn := range gameVersionReverse {
		if vn == name {
			return proto
		}
	}
	if n, err := strconv.Atoi(name); err == nil && version.Supported(int32(n)) {
		return int32(n)
	}
	return 763
}

// gameVersionReverse 唯一事实源：mcproto 数据面 GameVersion 表。
var gameVersionReverse = data.GameVersion

// ---------- JSON 传输层（node-ipc 轨，字节形态与历史一致） ----------

// jsonSink stdin/stdout JSON 行协议事件汇。
type jsonSink struct {
	outMu sync.Mutex
}

func (s *jsonSink) emit(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.outMu.Lock()
	_, _ = os.Stdout.Write(append(data, '\n'))
	s.outMu.Unlock()
}

func (s *jsonSink) WorkerReady(rt *jmRuntime) {
	s.emit(map[string]any{
		"evt":                   "worker-ready",
		"workerEpoch":           rt.workerEpoch,
		"workerEpochGeneration": rt.workerEpochGen,
		"botWorkerVersion":      botWorkerVersion,
		"maxBots":               rt.maxBots,
		"features":              []string{"fleet-v1"},
		"capacityGeneration":    rt.capacityGen,
	})
}

func (s *jsonSink) Heartbeat(active, connecting int64, rssBytes uint64, capacityGen int64) {
	s.emit(map[string]any{
		"evt":                "heartbeat",
		"activeBots":         active,
		"connectingBots":     connecting,
		"rssBytes":           rssBytes,
		"eventLoopP95Ms":     0,
		"droppedEvents":      0,
		"capacityGeneration": capacityGen,
	})
}

func (s *jsonSink) BotState(snaps []*jmSnapshot) {
	s.emit(map[string]any{"evt": "bot-state", "bots": snaps})
}

func (s *jsonSink) BotEvent(botID, typ string, data map[string]any) {
	s.emit(map[string]any{"evt": "bot-event", "botId": botID, "type": typ, "data": data})
}

func (s *jsonSink) BotError(errMsg string) {
	s.emit(map[string]any{"evt": "bot-error", "error": errMsg})
}

// runJMIPC JM JSON 兼容模式主循环。
func runJMIPC(workerEpochGen int) {
	sink := &jsonSink{}
	rt := newJMRuntime(workerEpochGen, sink)
	stop := make(chan struct{})
	go rt.heartbeatLoop(stop)
	go rt.stateLoop(stop)
	sink.WorkerReady(rt)

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 262144), 262144)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var head struct {
			Cmd string `json:"cmd"`
		}
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			sink.BotError("无效的 JSON 消息: " + line)
			continue
		}
		raw := json.RawMessage(line)
		switch head.Cmd {
		case "create-bots":
			var cmd struct {
				RequestID      string        `json:"requestId"`
				BatchID        string        `json:"batchId"`
				IdempotencyKey string        `json:"idempotencyKey"`
				Bots           []jmBotConfig `json:"bots"`
			}
			if err := json.Unmarshal(raw, &cmd); err != nil {
				sink.BotError("create-bots 解析失败: " + err.Error())
				continue
			}
			results := rt.createBots(cmd.Bots)
			sink.emit(map[string]any{
				"evt":            "batch-result",
				"requestId":      cmd.RequestID,
				"batchId":        cmd.BatchID,
				"idempotencyKey": cmd.IdempotencyKey,
				"results":        results,
			})
		case "stop-bots":
			var cmd struct {
				RequestID string   `json:"requestId"`
				BotIDs    []string `json:"botIds"`
			}
			if err := json.Unmarshal(raw, &cmd); err != nil {
				sink.BotError("stop-bots 解析失败: " + err.Error())
				continue
			}
			results := rt.stopBots(cmd.BotIDs)
			sink.emit(map[string]any{
				"evt":       "batch-result",
				"requestId": cmd.RequestID,
				"results":   results,
			})
		case "get-fleet-snapshot":
			var cmd struct {
				RequestID string `json:"requestId"`
			}
			_ = json.Unmarshal(raw, &cmd)
			sink.emit(map[string]any{"evt": "fleet-snapshot-result", "requestId": cmd.RequestID, "bots": rt.fleetSnapshot()})
		case "send-command":
			var cmd struct {
				BotID   string `json:"botId"`
				Command string `json:"command"`
			}
			if err := json.Unmarshal(raw, &cmd); err != nil {
				sink.BotError("send-command 解析失败: " + err.Error())
				continue
			}
			if err := rt.sendCommand(cmd.BotID, cmd.Command); err != nil {
				sink.BotError("send-command 失败: " + err.Error())
				continue
			}
			sink.emit(map[string]any{"evt": "command-sent", "botId": cmd.BotID, "command": cmd.Command})
		case "set-behavior":
			// 行为切换当前仅建/停时生效——明确不支持运行中切换
			sink.BotError("set-behavior 运行中切换暂未支持（创建时 behavior 字段生效）")
		case "command-schedule", "command-schedule-release", "command-schedule-cancel",
			"signal-actions", "run-script", "stop-script":
			sink.BotError("场景编排面暂未实现: " + head.Cmd)
		default:
			sink.BotError("未知命令: " + head.Cmd)
		}
	}
}

const botWorkerVersion = "0.1.2"
