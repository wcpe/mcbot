package main

// JianManager 的两种传输共用同一份连接、行为和容量状态。

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"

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
	Health                float64        `json:"health"`
	Food                  float64        `json:"food"`
	Dimension             string         `json:"dimension,omitempty"`
	CurrentStepID         string         `json:"currentStepId,omitempty"`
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
	Action(actionEvent)
	Progress(scriptProgress)
	Scheduled(scheduleResult)
}

type jmBotErrorDetailSink interface {
	BotErrorDetail(botID, errorCode, errMsg string)
}

func (rt *jmRuntime) emitBotErrorDetail(botID, errorCode, errMsg string) {
	if sink, ok := rt.sink.(jmBotErrorDetailSink); ok {
		sink.BotErrorDetail(botID, errorCode, errMsg)
		return
	}
	rt.sink.BotError(errMsg)
}

// botError 携带 Bot 关联与错误码的类型化错误：JSON 与 gRPC 层统一映射为
// 响应拒收 + 带 botId/errorCode 的 bot-error 事件（对齐 Node 编排语义）。
type botError struct {
	BotID     string
	ErrorCode string
	Message   string
}

func (e *botError) Error() string { return e.Message }

func newBotError(botID, errorCode, message string) *botError {
	return &botError{BotID: botID, ErrorCode: errorCode, Message: message}
}

func (rt *jmRuntime) emitBotErrorFor(err error, defaultBotID string) {
	var be *botError
	if errors.As(err, &be) {
		rt.emitBotErrorDetail(be.BotID, be.ErrorCode, be.Message)
		return
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		rt.emitBotErrorDetail(defaultBotID, coded.ErrorCode(), err.Error())
		return
	}
	rt.emitBotErrorDetail(defaultBotID, "", err.Error())
}

// ---------- 核心 ----------

// jmBotInstance 单 bot 运行时账本。
type jmBotInstance struct {
	game                 *gameControl
	cfg                  jmBotConfig
	ctx                  context.Context
	cancel               context.CancelFunc
	done                 chan struct{}
	ctl                  sync.Mutex
	b                    *bot.Bot
	plan                 behaviorPlan
	drive                driver
	scenario             *scenarioPlan
	scenarioFinished     bool
	runner               *scenarioRunner
	current              *runningAction
	history              []*runningAction
	signalHistory        map[string]signalReceipt
	signalOrder          []string
	script               *runningScript
	status, countedAs    string
	lastError, errorCode string
	endReason            string
}

type jmBotConfig struct {
	ID                     string          `json:"id"`
	Name                   string          `json:"name"`
	Host                   string          `json:"host"`
	Port                   int             `json:"port"`
	Username               string          `json:"username"`
	Version                string          `json:"version"`
	Auth                   string          `json:"auth"`
	Behavior               string          `json:"behavior"`
	SessionID              string          `json:"sessionId"`
	Generation             int64           `json:"generation"`
	ConfigHash             string          `json:"configHash"`
	BehaviorConfig         json.RawMessage `json:"behaviorConfig"`
	Scenario               json.RawMessage `json:"scenario"`
	ResumeStepID           string          `json:"resumeStepId"`
	CohortKey              string          `json:"cohortKey"`
	CorrelationSeed        string          `json:"correlationSeed"`
	DisablePhysics         *bool           `json:"disablePhysics"`
	ViewDistance           int             `json:"viewDistance"`
	Target                 string          `json:"target"`
	Bungee                 json.RawMessage `json:"bungee"`
	Server                 string          `json:"server"`
	ConnectNotBeforeUnixMs int64           `json:"connectNotBeforeUnixMs"`
	ConnectNotBefore       int64           `json:"connectNotBefore"`
}

// jmRuntime JM 模式进程级状态（传输无关核心）。
type jmRuntime struct {
	mu              sync.Mutex
	bots            map[string]*jmBotInstance
	workerEpoch     string
	workerEpochGen  int
	maxBots         int
	capacityGen     int64
	shared          *version.Registry
	activeBots      atomic.Int64
	connectingBots  atomic.Int64
	capacityChanged chan struct{}
	eventSeq        atomic.Int64
	scripts         map[string]*runningScript
	schedules       map[string]*runningSchedule
	tombstones      map[string]int64
	tombstoneOrder  []string
	nowFn           func() int64
	sleepFn         func(time.Duration)
	shuttingDown    bool
	rootCtx         context.Context
	rootCancel      context.CancelFunc
	createdAt       time.Time
	sink            jmEventSink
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
	rootCtx, rootCancel := context.WithCancel(context.Background())
	return &jmRuntime{
		bots:           map[string]*jmBotInstance{},
		workerEpoch:    hex.EncodeToString(uuid),
		workerEpochGen: workerEpochGen,
		maxBots:        maxBots,
		capacityGen:    1,
		shared:         version.NewRegistry(),
		scripts:        map[string]*runningScript{},
		schedules:      map[string]*runningSchedule{},
		tombstones:     map[string]int64{},
		rootCtx:        rootCtx,
		rootCancel:     rootCancel,
		createdAt:      time.Now(),
		sink:           sink,
	}
}

// heartbeatLoop 保留 10 秒资源心跳。受管 gRPC 连接在人数改变后额外通知 Worker，
// 短时间的批量变化合并为一次，避免逐人发送全量快照或反复读取运行时内存。
func (rt *jmRuntime) heartbeatLoop(stop <-chan struct{}) {
	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	var pending <-chan time.Time
	var rss uint64
	var lastActive, lastConnecting int64
	for {
		periodic := false
		select {
		case <-stop:
			return
		case <-rt.capacityChanged:
			if pending == nil {
				pending = time.After(100 * time.Millisecond)
			}
			continue
		case <-pending:
		case <-tk.C:
			periodic = true
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			rss = ms.Sys
		}
		pending = nil
		// 某个机器人从连接中切到在线需要更新两个计数，必须在同一临界区读取。
		rt.mu.Lock()
		active, connecting := rt.activeBots.Load(), rt.connectingBots.Load()
		rt.mu.Unlock()
		if !periodic && active == lastActive && connecting == lastConnecting {
			continue
		}
		lastActive, lastConnecting = active, connecting
		rt.sink.Heartbeat(active, connecting, rss, rt.capacityGen)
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

// 调用时持有 rt.mu。状态复制完成后在锁外发送，避免订阅方反压占用容量账本。
func (rt *jmRuntime) snapshotOf(inst *jmBotInstance) *jmSnapshot {
	snap := &jmSnapshot{
		ID:                    inst.cfg.ID,
		Status:                inst.status,
		Name:                  inst.cfg.Name,
		SessionID:             inst.cfg.SessionID,
		Generation:            int(inst.cfg.Generation),
		WorkerEpoch:           rt.workerEpoch,
		WorkerEpochGeneration: rt.workerEpochGen,
		EventSeq:              rt.eventSeq.Add(1),
		ReconnectCount:        0,
		ObservedAt:            time.Now().UnixMilli(),
		ConfigHash:            inst.cfg.ConfigHash,
		Behavior:              inst.plan.name,
	}
	if inst.runner != nil && !inst.scenarioFinished {
		snap.Behavior = "scenario_v2"
	}
	if inst.lastError != "" {
		snap.LastError = inst.lastError
	}
	if inst.errorCode != "" {
		snap.ErrorCode = inst.errorCode
	}
	if inst.b != nil && inst.status == "connected" {
		s := inst.b.State()
		snap.Position = &jmSnapshotPos{X: s.X, Y: s.Y, Z: s.Z}
		snap.Health, snap.Food, snap.Dimension = float64(s.Health), float64(s.Food), s.Dimension
		if inst.current != nil {
			snap.CurrentStepID = inst.current.step.ID
		} else if inst.runner != nil && !inst.scenarioFinished {
			snap.CurrentStepID = inst.runner.currentStepID()
		}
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

type jsonSink struct {
	process      *processControl
	writingSince atomic.Pointer[time.Time]
}

func (s *jsonSink) emit(v any) {
	s.process.outMu.Lock()
	defer s.process.outMu.Unlock()
	start := time.Now()
	s.writingSince.Store(&start)
	defer s.writingSince.Store(nil)
	s.process.writeJSONLocked(v)
}

// 父进程停止读输出时，上一条回复可能卡在写管道，下一条命令也无法移交，
// 导致扫描器看不到后面的 EOF。只在同一次输出持续阻塞时中止，允许慢命令正常执行。
func (s *jsonSink) handoff(lines chan<- string, line string) bool {
	select {
	case lines <- line:
		return true
	default:
	}
	ticker := time.NewTicker(inputDrainGrace / 2)
	defer ticker.Stop()
	for {
		select {
		case lines <- line:
			return true
		case <-s.process.ctx.Done():
			return false
		case now := <-ticker.C:
			if start := s.writingSince.Load(); start != nil && now.Sub(*start) >= inputDrainGrace {
				s.process.failOutput()
				return false
			}
		}
	}
}

func (s *jsonSink) WorkerReady(rt *jmRuntime) {
	s.emit(map[string]any{
		"evt":                   "worker-ready",
		"workerEpoch":           rt.workerEpoch,
		"workerEpochGeneration": rt.workerEpochGen,
		"botWorkerVersion":      botWorkerVersion,
		"maxBots":               rt.maxBots,
		"features":              workerFeatures(),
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

func (s *jsonSink) BotErrorDetail(botID, errorCode, errMsg string) {
	s.commandError("", botID, errorCode, errMsg)
}

func (s *jsonSink) commandError(requestID, botID, code, message string) {
	s.emit(struct {
		Event     string `json:"evt"`
		RequestID string `json:"requestId,omitempty"`
		BotID     string `json:"botId,omitempty"`
		ErrorCode string `json:"errorCode,omitempty"`
		Error     string `json:"error"`
	}{"bot-error", requestID, botID, code, message})
}

// Worker 旧命令曾在运行时直接上报错误，丢掉了 JSON 请求标识。统一由请求入口回复一次。
func (s *jsonSink) rejectCommand(requestID, botID string, err error) {
	var be *botError
	var field *json.UnmarshalTypeError
	switch {
	case errors.As(err, &be):
		code := be.ErrorCode
		if code == "" {
			// 旧 Worker 对未创建和未连接的 Bot 都未指定错误码。
			code = bot.ActionErrorNotConnected
		}
		s.commandError(requestID, be.BotID, code, be.Message)
	case errors.As(err, &field):
		s.commandError(requestID, botID, "invalid_json", "Worker 命令字段类型无效")
	default:
		code, message := actionFailure(err)
		s.commandError(requestID, botID, code, message)
	}
}

// runJMIPC JM JSON 兼容模式主循环。
func (p *processControl) runJMIPC(workerEpochGen int) int {
	sink := &jsonSink{process: p}
	rt := newJMRuntime(workerEpochGen, sink)
	stop := make(chan struct{})
	defer rt.shutdown()
	defer close(stop)
	go rt.heartbeatLoop(stop)
	go rt.stateLoop(stop)
	sink.WorkerReady(rt)

	lines := make(chan string)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 262144), 8<<20)
		for sc.Scan() {
			if !sink.handoff(lines, sc.Text()) {
				return
			}
		}
		if sc.Err() != nil {
			p.stop(&processExit{reason: "input_error", code: 1})
		} else {
			p.stop(&processExit{reason: "eof"})
		}
	}()
	for p.ctx.Err() == nil {
		var line string
		select {
		case line = <-lines:
			line = strings.TrimSpace(line)
		case <-p.ctx.Done():
			continue
		}
		if line == "" {
			continue
		}
		var head struct {
			Cmd       string `json:"cmd"`
			RequestID string `json:"requestId"`
		}
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			sink.commandError(head.RequestID, "", "invalid_json", "无效的 JSON 消息")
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
				sink.commandError(head.RequestID, "", "invalid_json", "create-bots 解析失败")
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
				RequestID  string   `json:"requestId"`
				Generation int64    `json:"generation"`
				BotIDs     []string `json:"botIds"`
			}
			if err := json.Unmarshal(raw, &cmd); err != nil {
				sink.commandError(head.RequestID, "", "invalid_json", "stop-bots 解析失败")
				continue
			}
			results := rt.stopGeneration(cmd.BotIDs, cmd.Generation)
			sink.emit(map[string]any{
				"evt":       "batch-result",
				"requestId": cmd.RequestID,
				"results":   results,
			})
		case "get-fleet-snapshot":
			sink.emit(map[string]any{"evt": "fleet-snapshot-result", "requestId": head.RequestID, "bots": rt.fleetSnapshot()})
		case "send-command":
			var cmd struct {
				BotID   string `json:"botId"`
				Command string `json:"command"`
			}
			if err := json.Unmarshal(raw, &cmd); err != nil {
				sink.commandError(head.RequestID, cmd.BotID, "invalid_json", "send-command 解析失败")
				continue
			}
			if err := rt.sendCommand(cmd.BotID, cmd.Command); err != nil {
				sink.rejectCommand(head.RequestID, cmd.BotID, err)
				continue
			}
			sink.emit(map[string]any{"evt": "command-sent", "botId": cmd.BotID, "command": cmd.Command})
		case "set-behavior", "command-schedule", "command-schedule-release", "command-schedule-cancel", "signal-actions", "run-script", "stop-script":
			if err := rt.handleJSON(sink, head.Cmd, raw); err != nil {
				sink.rejectCommand(head.RequestID, "", err)
			}
		default:
			sink.commandError(head.RequestID, "", "ACTION_UNSUPPORTED", "未知 Worker 命令")
		}
	}
	return p.exit().code
}

const botWorkerVersion = "0.2.0"

func workerFeatures() []string {
	return []string{"fleet-v1", "scenario-v2", "command-schedule-v1", "behavior-v1", "script-v1"}
}
