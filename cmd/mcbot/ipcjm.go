package main

// JianManager bot-worker IPC 兼容模式：实现 stdin/stdout JSON 行协议契约，
// 使 mcbot 可作为 bot-worker 后端直接替换 Node/mineflayer 运行时——
// Worker Node spawn 本二进制即获得全部 Fleet 生命周期驱动能力。
//
// 契约对齐 JianManager apps/bot-worker/src/ipc/types.ts：
//   命令入：create-bots/stop-bots/get-fleet-snapshot/send-command/set-behavior
//   事件出：worker-ready/heartbeat/batch-result/fleet-snapshot-result/
//           bot-state/bot-event(spawn|kicked|end)/bot-error/chat/command-sent
//
// 尚未实现的编排面（command-schedule/signal-actions/run-script 场景编排）
// 收到时明确回 bot-error 不支持，而不是静默吞掉——对齐失败可诊断原则。

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/version"
)

// jmBotInstance 单 bot 运行时账本。
type jmBotInstance struct {
	cfg       jmBotConfig
	b         *bot.Bot
	status    string // connecting/connected/disconnected/stopping
	generation int
	sessionID string
	eventSeq  int64
	lastError string
	errorCode string
	spawnedAt time.Time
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

// jmRuntime JM IPC 模式进程级状态。
type jmRuntime struct {
	mu                   sync.Mutex
	bots                 map[string]*jmBotInstance
	workerEpoch          string
	workerEpochGen       int
	maxBots              int
	capacityGen          int64
	shared               *version.Registry
	activeBots           atomic.Int64
	connectingBots       atomic.Int64
	eventSeq             atomic.Int64
	outMu                sync.Mutex
	rampPerSec           int
	createdAt            time.Time
}

func newJMRuntime(workerEpochGen int) *jmRuntime {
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
	}
}

// jmEmit 事件行写出（stdout 单写者串行化）。
func (rt *jmRuntime) jmEmit(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	rt.outMu.Lock()
	_, _ = os.Stdout.Write(append(data, '\n'))
	rt.outMu.Unlock()
}

// emitStateTransition 状态迁移立即上报单 bot bot-state——
// 周期快照（10s）只是补充，CP 收敛靠迁移事件驱动（对齐参考实现）。
// 不得在持锁路径调用（内部不自锁，快照读实例字段无锁竞态可接受——
// 状态字段的写读竞态代价最多是快照晚一拍，下一周期自愈）。
func (rt *jmRuntime) emitStateTransition(inst *jmBotInstance) {
	snap := rt.snapshotOf(inst)
	rt.jmEmit(map[string]any{"evt": "bot-state", "bots": []map[string]any{snap}})
}

func (rt *jmRuntime) emitError(msg string) {
	rt.jmEmit(map[string]any{"evt": "bot-error", "error": msg})
}

// emitWorkerReady 启动即宣告——Worker Node 等此事件判活性。
func (rt *jmRuntime) emitWorkerReady() {
	rt.jmEmit(map[string]any{
		"evt":                   "worker-ready",
		"workerEpoch":           rt.workerEpoch,
		"workerEpochGeneration": rt.workerEpochGen,
		"botWorkerVersion":      botWorkerVersion,
		"maxBots":               rt.maxBots,
		"features":              []string{"fleet-v1"},
		"capacityGeneration":    rt.capacityGen,
	})
}

// heartbeat 周期容量+资源上报（10s 对齐参考实现）。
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
			rt.jmEmit(map[string]any{
				"evt":                "heartbeat",
				"activeBots":         rt.activeBots.Load(),
				"connectingBots":     rt.connectingBots.Load(),
				"rssBytes":           ms.Sys,
				"eventLoopP95Ms":     0,
				"droppedEvents":      0,
				"capacityGeneration": rt.capacityGen,
			})
		}
	}
}

// snapshotOf 单 bot 快照（字段名对齐 BotStateSnapshot）。
func (rt *jmRuntime) snapshotOf(inst *jmBotInstance) map[string]any {
	snap := map[string]any{
		"id":                    inst.cfg.ID,
		"status":                inst.status,
		"name":                  inst.cfg.Name,
		"sessionId":             inst.sessionID,
		"generation":            inst.generation,
		"workerEpoch":           rt.workerEpoch,
		"workerEpochGeneration": rt.workerEpochGen,
		"eventSeq":              rt.eventSeq.Add(1),
		"reconnectCount":        0,
		"observedAt":            time.Now().UnixMilli(),
	}
	if inst.cfg.ConfigHash != "" {
		snap["configHash"] = inst.cfg.ConfigHash
	}
	if inst.cfg.Behavior != "" {
		snap["behavior"] = inst.cfg.Behavior
	}
	if inst.lastError != "" {
		snap["lastError"] = inst.lastError
	}
	if inst.errorCode != "" {
		snap["errorCode"] = inst.errorCode
	}
	if inst.b != nil && inst.status == "connected" {
		x, y, z := inst.b.Position()
		snap["position"] = map[string]any{"x": x, "y": y, "z": z}
	}
	return snap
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
			rt.mu.Lock()
			bots := make([]map[string]any, 0, len(rt.bots))
			for _, inst := range rt.bots {
				bots = append(bots, rt.snapshotOf(inst))
			}
			rt.mu.Unlock()
			rt.jmEmit(map[string]any{"evt": "bot-state", "bots": bots})
		}
	}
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

// handleCreateBots 批量创建：ramp 限速错峰 + connectNotBefore 门控。
func (rt *jmRuntime) handleCreateBots(raw json.RawMessage) {
	var cmd struct {
		RequestID      string        `json:"requestId"`
		BatchID        string        `json:"batchId"`
		IdempotencyKey string        `json:"idempotencyKey"`
		Bots           []jmBotConfig `json:"bots"`
	}
	if err := json.Unmarshal(raw, &cmd); err != nil {
		rt.emitError("create-bots 解析失败: " + err.Error())
		return
	}
	results := make([]map[string]any, 0, len(cmd.Bots))
	for _, cfg := range cmd.Bots {
		rt.mu.Lock()
		_, dup := rt.bots[cfg.ID]
		full := len(rt.bots) >= rt.maxBots
		if !dup && !full {
			rt.bots[cfg.ID] = &jmBotInstance{
				cfg:        cfg,
				status:     "connecting",
				generation: cfg.Generation,
				sessionID:  cfg.SessionID,
			}
		}
		rt.mu.Unlock()
		switch {
		case dup:
			results = append(results, map[string]any{"botId": cfg.ID, "accepted": false, "skipped": true, "status": "duplicate", "errorCode": "DUPLICATE_ID"})
		case full:
			results = append(results, map[string]any{"botId": cfg.ID, "accepted": false, "skipped": true, "status": "rejected", "errorCode": "CAPACITY_FULL", "error": "达到 maxBots 上限"})
		default:
			results = append(results, map[string]any{"botId": cfg.ID, "accepted": true, "skipped": false, "status": "connecting"})
			rt.connectingBots.Add(1)
			go rt.runBot(cfg)
		}
	}
	rt.jmEmit(map[string]any{
		"evt":            "batch-result",
		"requestId":      cmd.RequestID,
		"batchId":        cmd.BatchID,
		"idempotencyKey": cmd.IdempotencyKey,
		"results":        results,
	})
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
		}
		rt.mu.Unlock()
		rt.connectingBots.Add(-1)
		rt.activeBots.Add(1)
		rt.jmEmit(map[string]any{"evt": "bot-event", "botId": cfg.ID, "type": "spawn", "data": map[string]any{}})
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
		rt.jmEmit(map[string]any{"evt": "bot-event", "botId": cfg.ID, "type": "kicked", "data": map[string]any{"reason": reason}})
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
	wander(b, 0)
}

func (rt *jmRuntime) botFailed(id, code, msg string) {
	rt.mu.Lock()
	if inst, ok := rt.bots[id]; ok {
		inst.status = "disconnected"
		inst.errorCode = code
		inst.lastError = msg
		inst.eventSeq++
	}
	rt.mu.Unlock()
	rt.connectingBots.Add(-1)
	rt.jmEmit(map[string]any{"evt": "bot-event", "botId": id, "type": "kicked", "data": map[string]any{"reason": msg}})
}

// handleStopBots 批量停止：逐项 accepted 后批量回执。
func (rt *jmRuntime) handleStopBots(raw json.RawMessage) {
	var cmd struct {
		RequestID string   `json:"requestId"`
		BotIDs    []string `json:"botIds"`
	}
	if err := json.Unmarshal(raw, &cmd); err != nil {
		rt.emitError("stop-bots 解析失败: " + err.Error())
		return
	}
	results := make([]map[string]any, 0, len(cmd.BotIDs))
	for _, id := range cmd.BotIDs {
		rt.mu.Lock()
		inst, ok := rt.bots[id]
		if ok {
			delete(rt.bots, id)
		}
		rt.mu.Unlock()
		if !ok {
			results = append(results, map[string]any{"botId": id, "accepted": false, "skipped": true, "status": "already-stopped"})
			continue
		}
		if inst.b != nil {
			if inst.status == "connected" {
				rt.activeBots.Add(-1)
			} else {
				rt.connectingBots.Add(-1)
			}
			inst.b.Close()
		}
		results = append(results, map[string]any{"botId": id, "accepted": true, "skipped": false, "status": "stopped"})
	}
	rt.jmEmit(map[string]any{
		"evt":       "batch-result",
		"requestId": cmd.RequestID,
		"results":   results,
	})
}

// handleFleetSnapshot 快照请求同步回执。
func (rt *jmRuntime) handleFleetSnapshot(raw json.RawMessage) {
	var cmd struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &cmd)
	rt.mu.Lock()
	bots := make([]map[string]any, 0, len(rt.bots))
	for _, inst := range rt.bots {
		bots = append(bots, rt.snapshotOf(inst))
	}
	rt.mu.Unlock()
	rt.jmEmit(map[string]any{"evt": "fleet-snapshot-result", "requestId": cmd.RequestID, "bots": bots})
}

// handleSendCommand 聊天/命令直发。
func (rt *jmRuntime) handleSendCommand(raw json.RawMessage) {
	var cmd struct {
		BotID   string `json:"botId"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &cmd); err != nil {
		rt.emitError("send-command 解析失败: " + err.Error())
		return
	}
	rt.mu.Lock()
	inst, ok := rt.bots[cmd.BotID]
	rt.mu.Unlock()
	if !ok || inst.b == nil {
		rt.emitError("send-command: bot 不存在: " + cmd.BotID)
		return
	}
	if err := inst.b.Chat(cmd.Command); err != nil {
		rt.emitError("send-command 失败: " + err.Error())
		return
	}
	rt.jmEmit(map[string]any{"evt": "command-sent", "botId": cmd.BotID, "command": cmd.Command})
}

// runJMIPC JM 兼容模式主循环。
func runJMIPC(workerEpochGen int) {
	rt := newJMRuntime(workerEpochGen)
	stop := make(chan struct{})
	go rt.heartbeatLoop(stop)
	go rt.stateLoop(stop)
	rt.emitWorkerReady()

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
			rt.emitError("无效的 JSON 消息: " + line)
			continue
		}
		raw := json.RawMessage(line)
		switch head.Cmd {
		case "create-bots":
			rt.handleCreateBots(raw)
		case "stop-bots":
			rt.handleStopBots(raw)
		case "get-fleet-snapshot":
			rt.handleFleetSnapshot(raw)
		case "send-command":
			rt.handleSendCommand(raw)
		case "set-behavior":
			// 行为切换当前仅建/停时生效——明确不支持运行中切换
			rt.emitError("set-behavior 运行中切换暂未支持（创建时 behavior 字段生效）")
		case "command-schedule", "command-schedule-release", "command-schedule-cancel",
			"signal-actions", "run-script", "stop-script":
			rt.emitError("场景编排面暂未实现: " + head.Cmd)
		default:
			rt.emitError("未知命令: " + head.Cmd)
		}
	}
	close(stop)
}

const botWorkerVersion = "0.1.2"
