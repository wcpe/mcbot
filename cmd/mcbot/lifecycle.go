package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/version"
)

func validBotUsername(name string) bool {
	return name != "" && len(name) <= 16 && !strings.ContainsAny(name, "\x00\r\n \t")
}

func (c *jmBotConfig) prepare() (*jmBotInstance, error) {
	if c.ID == "" || strings.TrimSpace(c.Host) == "" || strings.ContainsAny(c.Host, "\x00\r\n") || c.Port < 1 || c.Port > 65535 || c.Generation < 0 {
		return nil, fmt.Errorf("无效的机器人标识、代次或服务地址")
	}
	auth := strings.ToLower(strings.TrimSpace(c.Auth))
	if auth != "" && auth != "offline" && auth != "online" || len(c.Bungee) > 0 && string(c.Bungee) != "null" {
		return nil, fmt.Errorf("认证方式必须是 offline 或 online，且不支持 bungee 转发")
	}
	if c.Name == "" {
		c.Name = c.Username
	}
	if c.Username == "" {
		c.Username = c.Name
	}
	if !validBotUsername(c.Username) {
		return nil, fmt.Errorf("无效的游戏用户名")
	}
	if c.Version == "" {
		c.Version = "1.20.1"
	}
	if _, ok := version.Resolve(c.Version); !ok {
		return nil, fmt.Errorf("不支持的游戏版本")
	}
	if c.ViewDistance < 0 || c.ViewDistance > 32 {
		return nil, fmt.Errorf("视距超出 0..32")
	}
	if c.ViewDistance == 0 {
		c.ViewDistance = defaultBotViewDistance()
	}
	if c.ConnectNotBeforeUnixMs == 0 {
		c.ConnectNotBeforeUnixMs = c.ConnectNotBefore
	}
	plan, err := parseBehavior(c.Behavior, c.Target, c.BehaviorConfig)
	if err != nil {
		return nil, fmt.Errorf("行为配置无效")
	}
	scenario, err := parseScenario(*c)
	if err != nil {
		return nil, fmt.Errorf("场景配置无效")
	}
	return &jmBotInstance{cfg: *c, plan: plan, scenario: scenario, status: "connecting", done: make(chan struct{})}, nil
}

func defaultBotViewDistance() int {
	if raw := strings.TrimSpace(os.Getenv("JM_BOT_WORKER_VIEW_DISTANCE")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value >= 2 && value <= 32 {
			return value
		}
	}
	return 2
}

func resolveBotPhysicsEnabled(cfg jmBotConfig) bool {
	if cfg.DisablePhysics != nil {
		return !*cfg.DisablePhysics
	}
	if raw := strings.TrimSpace(string(cfg.Scenario)); raw != "" && raw != "null" {
		return true
	}
	behavior := strings.ToLower(strings.TrimSpace(cfg.Behavior))
	if behavior == "" {
		behavior = "idle"
	}
	return behavior != "idle"
}

// 容量变动和实例归属在同一临界区内提交，失败、取消和掉线只归还一次。
func (rt *jmRuntime) account(i *jmBotInstance, next string) {
	if next == i.countedAs {
		return
	}
	switch i.countedAs {
	case "connecting":
		rt.connectingBots.Add(-1)
	case "active":
		rt.activeBots.Add(-1)
	}
	switch next {
	case "connecting":
		rt.connectingBots.Add(1)
	case "active":
		rt.activeBots.Add(1)
	}
	i.countedAs = next
	// 调用方持有 rt.mu，只发非阻塞通知。普通 JSON 通道不启用提前上报。
	select {
	case rt.capacityChanged <- struct{}{}:
	default:
	}
}

func (rt *jmRuntime) createBots(cfgs []jmBotConfig) []jmItemResult {
	out := make([]jmItemResult, len(cfgs))
	for n, cfg := range cfgs {
		r := jmItemResult{BotID: cfg.ID, Status: "rejected", Skipped: true}
		i, err := cfg.prepare()
		if err != nil {
			r.ErrorCode = "INVALID_CONFIG"
			r.Error = err.Error()
			out[n] = r
			continue
		}
		rt.mu.Lock()
		prev := rt.bots[cfg.ID]
		switch {
		case prev != nil && (prev.status != "disconnected" || cfg.Generation <= prev.cfg.Generation && cfg.Generation > 0):
			r.Status = "duplicate"
			r.ErrorCode = "DUPLICATE_ID"
			r.Error = "ID 已被占用或代次过期"
		case rt.activeBots.Load()+rt.connectingBots.Load() >= int64(rt.maxBots):
			r.ErrorCode = "CAPACITY_FULL"
			r.Error = "达到 maxBots 上限"
		default:
			i.ctx, i.cancel = context.WithCancel(context.Background())
			rt.bots[cfg.ID] = i
			rt.account(i, "connecting")
			r.Accepted, r.Skipped, r.Status = true, false, "connecting"
		}
		rt.mu.Unlock()
		out[n] = r
		if r.Accepted {
			go rt.runBot(i)
		}
	}
	return out
}

func (rt *jmRuntime) stopBots(ids []string) []jmItemResult { return rt.stopGeneration(ids, 0) }

func (rt *jmRuntime) stopGeneration(ids []string, generation int64) []jmItemResult {
	out := make([]jmItemResult, len(ids))
	var stops []*jmBotInstance
	rt.mu.Lock()
	for n, id := range ids {
		r := jmItemResult{BotID: id, Status: "already-stopped", Skipped: true}
		i := rt.bots[id]
		switch {
		case i == nil || i.status == "stopping":
		case generation < 0:
			r.Status = "rejected"
			r.ErrorCode = "INVALID_GENERATION"
			r.Error = "代次非法"
		case generation > 0 && generation < i.cfg.Generation:
			r.Status = "rejected"
			r.ErrorCode = "STALE_GENERATION"
			r.Error = "代次不匹配"
		default:
			i.status = "stopping"
			rt.account(i, "")
			i.cancel()
			stops = append(stops, i)
			r.Status, r.Accepted, r.Skipped = "stopped", true, false
		}
		out[n] = r
	}
	rt.mu.Unlock()
	for _, i := range stops {
		<-i.done
		rt.mu.Lock()
		i.status = "stopped"
		if rt.bots[i.cfg.ID] == i {
			delete(rt.bots, i.cfg.ID)
		}
		snap := rt.snapshotOf(i)
		rt.mu.Unlock()
		rt.sink.BotState([]*jmSnapshot{snap})
	}
	return out
}

func (rt *jmRuntime) shutdown() {
	rt.stopAllScripts()
	rt.shutdownSchedules()
	rt.mu.Lock()
	ids := make([]string, 0, len(rt.bots))
	for id := range rt.bots {
		ids = append(ids, id)
	}
	rt.mu.Unlock()
	rt.stopBots(ids)
}

func (rt *jmRuntime) runBot(i *jmBotInstance) {
	defer close(i.done)
	defer i.cancel()
	defer func() {
		if cause := recover(); cause != nil {
			rt.fail(i, "PANIC", "机器人异常已隔离")
		}
	}()
	cfg := i.cfg
	if delay := time.Until(time.UnixMilli(cfg.ConnectNotBeforeUnixMs)); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-i.ctx.Done():
			return
		case <-timer.C:
		}
	}
	if i.ctx.Err() != nil {
		return
	}
	protocol, _ := version.Resolve(cfg.Version)
	b := &bot.Bot{Username: cfg.Username, Protocol: protocol, ViewDistance: cfg.ViewDistance, SharedReg: rt.shared, Entities: bot.NewEntityTrackerForVersion(protocol)}
	if strings.EqualFold(strings.TrimSpace(cfg.Auth), "online") {
		authenticator, err := newOnlineModeAuthenticatorFromEnv()
		if err != nil {
			rt.fail(i, "AUTH_CONFIG_INVALID", "在线认证配置无效")
			return
		}
		b.OnlineMode = authenticator
	}
	// JM 编排需要可查询的权威背包状态：库层默认关闭，这里按运行时显式启用。
	b.Inventory = bot.NewInventoryTracker()
	// 独立 Bot 可在空闲时接管键盘，仍遵守明确关闭物理的配置。
	if i.scenario == nil && cfg.SessionID == "" && cfg.Generation == 0 && cfg.ConfigHash == "" {
		i.game = newGameControl()
		b.OnMessage = i.game.record
	}
	if resolveBotPhysicsEnabled(cfg) || (i.game != nil && cfg.DisablePhysics == nil) {
		b.World = bot.NewWorldStore()
	}
	addr := net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(cfg.Host, "["), "]"), strconv.Itoa(cfg.Port))
	if err := b.ConnectContext(i.ctx, addr); err != nil {
		code, message, _ := connectionFailure(err)
		rt.fail(i, code, message)
		return
	}
	defer b.Close()
	closer := context.AfterFunc(i.ctx, b.Close)
	defer closer()
	ended := make(chan error, 1)
	b.OnDisconnect = func(string) {
		rt.mu.Lock()
		i.endReason = "连接意外中断"
		rt.mu.Unlock()
	}
	go func() { ended <- b.Run() }()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-i.ctx.Done():
		<-ended
		return
	case <-ended:
		rt.fail(i, "CONNECT_ENDED", "连接意外中断")
		return
	case <-timer.C:
		b.Close()
		<-ended
		rt.fail(i, "CONNECT_TIMEOUT", "未收到出生位置")
		return
	case <-b.Spawned():
	}
	rt.mu.Lock()
	if rt.bots[cfg.ID] != i || i.ctx.Err() != nil {
		rt.mu.Unlock()
		b.Close()
		<-ended
		return
	}
	i.b, i.status = b, "connected"
	rt.account(i, "active")
	snap := rt.snapshotOf(i)
	rt.mu.Unlock()
	rt.sink.BotState([]*jmSnapshot{snap})
	rt.sink.BotEvent(cfg.ID, "spawn", map[string]any{"generation": cfg.Generation})
	var scenarioDone chan struct{}
	if i.scenario != nil {
		scenarioDone = make(chan struct{})
		go func() {
			defer close(scenarioDone)
			defer func() {
				if recover() != nil {
					rt.behaviorError(i, ipcActionPanicError())
					b.Close()
				}
			}()
			rt.runScenario(i)
		}()
	} else {
		rt.restoreBehavior(i)
	}
	<-ended
	i.ctl.Lock()
	i.drive.halt()
	i.ctl.Unlock()
	rt.mu.Lock()
	script := i.script
	rt.mu.Unlock()
	if script != nil {
		script.cancel()
		<-script.done
	}
	if scenarioDone != nil {
		<-scenarioDone
	}
	rt.fail(i, "CONNECT_ENDED", "连接意外中断")
}

func (rt *jmRuntime) fail(i *jmBotInstance, code, msg string) {
	rt.mu.Lock()
	if rt.bots[i.cfg.ID] != i || i.status == "disconnected" || i.status == "stopping" {
		rt.mu.Unlock()
		return
	}
	rt.account(i, "")
	i.cancel()
	i.status, i.errorCode, i.lastError = "disconnected", code, msg
	i.b = nil
	snap := rt.snapshotOf(i)
	rt.mu.Unlock()
	rt.sink.BotState([]*jmSnapshot{snap})
	rt.sink.BotEvent(i.cfg.ID, "kicked", map[string]any{"reason": msg, "generation": i.cfg.Generation})
}

func (rt *jmRuntime) sendCommand(id, command string) error {
	rt.mu.Lock()
	i := rt.bots[id]
	if i == nil {
		rt.mu.Unlock()
		return newBotError(id, "", fmt.Sprintf("Bot %s 不存在", id))
	}
	if i.status != "connected" || i.b == nil || i.ctx.Err() != nil {
		rt.mu.Unlock()
		return newBotError(id, "", fmt.Sprintf("Bot %s 未连接到 MC 服务器", id))
	}
	b := i.b
	rt.mu.Unlock()
	return b.Chat(command)
}

func (rt *jmRuntime) behaviorError(i *jmBotInstance, err error) {
	_, message := actionFailure(err)
	rt.mu.Lock()
	if rt.bots[i.cfg.ID] != i || i.ctx.Err() != nil {
		rt.mu.Unlock()
		return
	}
	i.errorCode, i.lastError = "BEHAVIOR_FAILED", message
	snap := rt.snapshotOf(i)
	rt.mu.Unlock()
	rt.sink.BotState([]*jmSnapshot{snap})
	rt.sink.BotEvent(i.cfg.ID, "error", map[string]any{"error": snap.LastError})
}

func (rt *jmRuntime) restoreBehavior(i *jmBotInstance) {
	i.ctl.Lock()
	defer i.ctl.Unlock()
	rt.mu.Lock()
	if i.ctx.Err() != nil || i.b == nil || i.script != nil || i.scenario != nil && !i.scenarioFinished {
		rt.mu.Unlock()
		return
	}
	plan, b := i.plan, i.b
	rt.mu.Unlock()
	select {
	case <-b.Done():
		return
	default:
	}
	i.drive.start(i.ctx, b, plan, func(err error) { rt.behaviorError(i, err) })
}

func (rt *jmRuntime) setBehavior(id, name, target string, raw json.RawMessage) error {
	plan, err := parseBehavior(name, target, raw)
	if err != nil {
		return newBotError(id, bot.ActionErrorInvalidArgument, "行为配置无效")
	}
	rt.mu.Lock()
	i := rt.bots[id]
	switch {
	case i == nil:
		rt.mu.Unlock()
		return newBotError(id, "", fmt.Sprintf("Bot %s 不存在", id))
	case i.scenario != nil:
		rt.mu.Unlock()
		return newBotError(id, "fleet_managed", fmt.Sprintf("Bot %s 由 Fleet 场景管理", id))
	case i.status != "connected" || i.b == nil || i.ctx.Err() != nil:
		rt.mu.Unlock()
		return newBotError(id, "", fmt.Sprintf("Bot %s 未连接到 MC 服务器", id))
	}
	rt.mu.Unlock()
	i.ctl.Lock()
	defer i.ctl.Unlock()
	rt.mu.Lock()
	if i.ctx.Err() != nil || rt.bots[id] != i || i.script != nil {
		rt.mu.Unlock()
		return newBotError(id, ipcActionNotReady, "机器人已离线或正在执行脚本")
	}
	b := i.b
	i.plan = plan
	i.errorCode, i.lastError = "", ""
	snap := rt.snapshotOf(i)
	rt.mu.Unlock()
	i.drive.start(i.ctx, b, plan, func(err error) { rt.behaviorError(i, err) })
	rt.sink.BotState([]*jmSnapshot{snap})
	return nil
}
