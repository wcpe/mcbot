package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/mcbot/bot"
)

type point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

func (p point) valid() bool {
	return !math.IsNaN(p.X) && !math.IsInf(p.X, 0) &&
		!math.IsNaN(p.Y) && !math.IsInf(p.Y, 0) &&
		!math.IsNaN(p.Z) && !math.IsInf(p.Z, 0) &&
		math.Abs(p.X) <= 3e7 && math.Abs(p.Z) <= 3e7 && math.Abs(p.Y) <= 2e7
}
func (p point) distance(s bot.State) float64 {
	return math.Hypot(math.Hypot(p.X-s.X, p.Z-s.Z), p.Y-s.Y)
}

type operation struct {
	Action     string  `json:"action"`
	Type       string  `json:"type"`
	Message    string  `json:"message"`
	Text       string  `json:"text"`
	Command    string  `json:"command"`
	Pos        *point  `json:"pos"`
	Duration   int64   `json:"duration"`
	DurationMS int64   `json:"durationMs"`
	Timeout    int64   `json:"timeoutMs"`
	Radius     float64 `json:"radius"`
	Slot       int16   `json:"slot"`
	Button     int8    `json:"button"`
	Hand       int32   `json:"hand"`
	Entity     int32   `json:"entity"`
	Face       *int32  `json:"face"`
	Yaw        float32 `json:"yaw"`
	Pitch      float32 `json:"pitch"`
}

func (o operation) kind() string {
	if o.Action != "" {
		return o.Action
	}
	return o.Type
}

func (o operation) actionRequest() (bot.ActionRequest, bool) {
	request := bot.ActionRequest{}
	switch o.kind() {
	case "move":
		if o.Pos == nil {
			return request, false
		}
		radius := o.Radius
		if radius <= 0 {
			radius = .6
		}
		return bot.ActionRequest{Kind: bot.ActionMoveTo, X: o.Pos.X, Y: o.Pos.Y, Z: o.Pos.Z, Radius: radius}, true
	case "move_to":
		if o.Pos == nil {
			return request, false
		}
		radius := o.Radius
		if radius <= 0 {
			radius = .6
		}
		return bot.ActionRequest{Kind: bot.ActionMoveTo, X: o.Pos.X, Y: o.Pos.Y, Z: o.Pos.Z, Radius: radius}, true
	case "look":
		return bot.ActionRequest{Kind: bot.ActionLook, Yaw: o.Yaw, Pitch: o.Pitch}, true
	case "look_move":
		if o.Pos == nil {
			return request, false
		}
		return bot.ActionRequest{Kind: bot.ActionLookMove, X: o.Pos.X, Y: o.Pos.Y, Z: o.Pos.Z, Yaw: o.Yaw, Pitch: o.Pitch}, true
	case "switch_item":
		return bot.ActionRequest{Kind: bot.ActionSwitchItem, Slot: o.Slot}, true
	case "attack":
		return bot.ActionRequest{Kind: bot.ActionAttack, EntityID: o.Entity, Nearest: o.Entity == 0, Hostile: true, Engage: o.Entity != 0}, true
	case "interact_entity":
		return bot.ActionRequest{Kind: bot.ActionInteractEntity, EntityID: o.Entity, Hand: o.Hand}, true
	case "use_item":
		return bot.ActionRequest{Kind: bot.ActionUseItem, Hand: o.Hand}, true
	case "respawn":
		return bot.ActionRequest{Kind: bot.ActionRespawn}, true
	case "click_slot":
		return bot.ActionRequest{Kind: bot.ActionClickSlot, Slot: o.Slot, Button: o.Button}, true
	case "close_window":
		return bot.ActionRequest{Kind: bot.ActionCloseWindow}, true
	case "interact", "place", "dig":
		if o.Pos == nil {
			return request, false
		}
		face := int32(1)
		if o.Face != nil {
			face = *o.Face
		}
		return bot.ActionRequest{Kind: o.kind(), X: o.Pos.X, Y: o.Pos.Y, Z: o.Pos.Z, Face: face}, true
	default:
		return request, false
	}
}

func (o operation) validate() error {
	if o.Hand < 0 || o.Hand > 1 || o.Pitch < -90 || o.Pitch > 90 {
		return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: "无效的手或视角"}
	}
	if o.DurationMS < 0 || o.DurationMS > 86400000 || o.Duration < 0 || o.Duration > 86400000 || o.Timeout < 0 || o.Timeout > 86400000 || o.Radius < 0 {
		return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: "动作时长或半径无效"}
	}
	if o.Face != nil && (*o.Face < 0 || *o.Face > 5) {
		return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: "方块面应为 0..5"}
	}
	switch o.kind() {
	case "chat":
		if strings.TrimSpace(o.Message) == "" {
			return fmt.Errorf("缺少消息")
		}
	case "command":
		if strings.TrimSpace(o.Command) == "" {
			return fmt.Errorf("缺少命令")
		}
	case "move", "move_to", "look_move", "interact", "place", "dig":
		if o.Pos == nil {
			return &bot.ActionError{Code: bot.ActionErrorInvalidArgument, Message: fmt.Sprintf("%s 需要坐标", o.kind())}
		}
	case "switch_item":
	case "wait", "log", "attack", "use_item", "jump", "swing", "respawn", "look", "click_slot", "close_window", "wait_window", "interact_entity":
	default:
		return &bot.ActionError{Code: bot.ActionErrorUnsupported, Message: fmt.Sprintf("未知动作 %q", o.kind())}
	}
	if request, ok := o.actionRequest(); ok {
		return request.Validate()
	}
	return nil
}

type behaviorConfig struct {
	Target       string          `json:"target"`
	Steps        []operation     `json:"steps"`
	Loop         bool            `json:"loop"`
	StartDelayMs int64           `json:"startDelayMs"`
	Phases       []behaviorPhase `json:"phases"`
	IntervalMs   int64           `json:"intervalMs"`
	Message      string          `json:"message"`
	Spread       bool            `json:"spread"`
}
type behaviorPhase struct {
	DurationMs int64           `json:"durationMs"`
	Behavior   string          `json:"behavior"`
	Target     string          `json:"target"`
	Config     json.RawMessage `json:"config"`
}
type behaviorPlan struct {
	name, target          string
	stationary, noRespawn bool
	config                behaviorConfig
	points                []point
	phases                []behaviorPlan
	duration              time.Duration
}

func parseBehavior(name, target string, raw json.RawMessage) (behaviorPlan, error) {
	return decodeBehavior(name, target, raw, false)
}

func decodeBehavior(name, target string, raw json.RawMessage, nested bool) (behaviorPlan, error) {
	if name == "" || name == "stay" {
		name = "idle"
	}
	if name == "roam" {
		name = "wander"
	}
	p := behaviorPlan{name: name, target: target}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p.config); err != nil {
			return p, fmt.Errorf("行为配置无效: %w", err)
		}
	}
	cfg := p.config
	if p.target == "" {
		p.target = cfg.Target
	}
	if cfg.IntervalMs < 0 || cfg.IntervalMs > 86400000 || cfg.StartDelayMs < 0 || cfg.StartDelayMs > 86400000 {
		return p, fmt.Errorf("行为时间无效")
	}
	switch name {
	case "idle", "wander", "digger", "hopper", "builder", "chatter":
	case "combat":
		if p.target != "" && p.target != "hostile" && p.target != "all" {
			return p, fmt.Errorf("战斗目标应为 hostile 或 all")
		}
	case "follow":
		if strings.TrimSpace(p.target) == "" {
			return p, fmt.Errorf("跟随需要玩家名")
		}
	case "patrol", "guard":
		if name == "guard" && p.target == "" {
			break
		}
		for _, rawPoint := range strings.Split(p.target, ";") {
			parts := strings.Split(rawPoint, ",")
			if len(parts) != 3 {
				return p, fmt.Errorf("目标点应为 x,y,z，以分号分隔")
			}
			var pos point
			for i, pv := range []*float64{&pos.X, &pos.Y, &pos.Z} {
				n, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
				if err != nil {
					return p, fmt.Errorf("坐标无效: %s", parts[i])
				}
				*pv = n
			}
			if !pos.valid() {
				return p, fmt.Errorf("坐标超出范围")
			}
			p.points = append(p.points, pos)
		}
	case "custom":
		if len(cfg.Steps) == 0 || len(cfg.Steps) > 256 {
			return p, fmt.Errorf("自定义行为需要 1..256 个步骤")
		}
		for i, op := range cfg.Steps {
			if err := op.validate(); err != nil {
				return p, fmt.Errorf("步骤 %d: %w", i+1, err)
			}
		}
	case "orchestrated":
		if nested || len(cfg.Phases) == 0 || len(cfg.Phases) > 128 {
			return p, fmt.Errorf("编排需要 1..128 个非嵌套阶段")
		}
		for i, phase := range cfg.Phases {
			if phase.DurationMs <= 0 || phase.DurationMs > 86400000 || phase.Behavior == "" {
				return p, fmt.Errorf("阶段 %d 时长或行为无效", i+1)
			}
			switch phase.Behavior {
			case "idle", "follow", "patrol", "guard", "custom":
			default:
				return p, fmt.Errorf("阶段 %d 行为不合法", i+1)
			}
			child, err := decodeBehavior(phase.Behavior, phase.Target, phase.Config, true)
			if err != nil {
				return p, fmt.Errorf("阶段 %d: %w", i+1, err)
			}
			child.duration = time.Duration(phase.DurationMs) * time.Millisecond
			p.phases = append(p.phases, child)
		}
	default:
		return p, fmt.Errorf("不支持行为 %q", name)
	}
	return p, nil
}

// 同一连接只允许一个行为写入者。返回切换回执前必须等旧行为完成收尾。
type driver struct {
	mu   sync.Mutex
	stop context.CancelFunc
	done chan struct{}
}

func (d *driver) stopLocked() {
	if d.stop != nil {
		done := d.done
		d.stop()
		d.stop = nil
		d.done = nil
		if done != nil {
			<-done
		}
	}
}
func (d *driver) halt() { d.mu.Lock(); defer d.mu.Unlock(); d.stopLocked() }

func (d *driver) start(parent context.Context, b *bot.Bot, plan behaviorPlan, report func(error)) <-chan struct{} {
	return d.startObserved(parent, b, plan, report, nil)
}

type behaviorEventSink func(typ string, data map[string]any)

func (d *driver) startObserved(parent context.Context, b *bot.Bot, plan behaviorPlan, report func(error), events behaviorEventSink) <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if parent.Err() != nil {
		return parent.Done()
	}
	d.stopLocked()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	d.stop, d.done = cancel, done
	go func() {
		defer close(done)
		defer cancel()
		defer func() {
			if recover() != nil {
				b.Close()
				report(fmt.Errorf("行为异常已隔离"))
			}
		}()
		select {
		case <-ctx.Done():
			return
		case <-b.Done():
			return
		case <-b.Spawned():
		}
		if err := runBehavior(ctx, b, plan, events, report); err != nil && ctx.Err() == nil && err != context.Canceled {
			report(err)
		}
	}()
	return done
}

func pause(ctx context.Context, b *bot.Bot, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.Done():
		return fmt.Errorf("连接已关闭")
	case <-timer.C:
		return nil
	}
}

// 以一个时间窗内的净位移判断受阻，避免墙角小幅左右摆动一直刷新进度。
// 休息、死亡和切换世界时丢弃旧锚点，不把主动静止当作卡住。
type wanderProgress struct {
	since time.Time
	x, z  float64
	world uint64
}

func (w *wanderProgress) stalled(now time.Time, s bot.State, moving bool) bool {
	if !moving {
		w.since = time.Time{}
		return false
	}
	if w.since.IsZero() || w.world != s.WorldSeq || math.Hypot(s.X-w.x, s.Z-w.z) >= .8 {
		*w = wanderProgress{since: now, x: s.X, z: s.Z, world: s.WorldSeq}
		return false
	}
	if now.Sub(w.since) < time.Second {
		return false
	}
	w.since = now
	return true
}

func runBehavior(ctx context.Context, b *bot.Bot, p behaviorPlan, events behaviorEventSink, report func(error)) error {
	defer b.StopMoving()
	if p.config.StartDelayMs > 0 {
		if err := pause(ctx, b, time.Duration(p.config.StartDelayMs)*time.Millisecond); err != nil {
			return err
		}
	}
	switch p.name {
	case "orchestrated":
		return runOrchestrated(ctx, b, p, events, report)
	case "custom":
		for {
			for n, op := range p.config.Steps {
				if err := runOperation(ctx, b, op); err != nil {
					if ctx.Err() != nil || b.Done() == nil {
						return err
					}
					select {
					case <-b.Done():
						return err
					default:
					}
					if report != nil {
						report(fmt.Errorf("custom 步骤 %d 执行失败: %w", n, err))
					}
				}
				if err := pause(ctx, b, 50*time.Millisecond); err != nil {
					return err
				}
			}
			if !p.config.Loop {
				if events != nil {
					events("custom-complete", map[string]any{"steps": len(p.config.Steps)})
				}
				return nil
			}
		}
	case "idle":
		return nil
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(b.Username))
	seed := int64(h.Sum64())
	rng := rand.New(rand.NewSource(seed))
	initial := b.State()
	home := point{initial.X, initial.Y, initial.Z}
	if len(p.points) > 0 {
		home = p.points[0]
	}
	waypoint := 0
	var nextGoal, nextOp, nextRespawn time.Time
	var goal point
	var sprint, rest bool
	var progress wanderProgress
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.Done():
			return nil
		case now := <-ticker.C:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s := b.State()
			if s.HealthKnown && s.Health <= 0 {
				progress = wanderProgress{}
				if p.noRespawn {
					continue
				}
				if nextRespawn.IsZero() {
					nextRespawn = now.Add(time.Second)
				}
				if !now.Before(nextRespawn) {
					if err := b.Respawn(); err != nil {
						return err
					}
					nextRespawn = now.Add(3 * time.Second)
				}
				continue
			}
			nextRespawn = time.Time{}
			switch p.name {
			case "follow":
				var target *bot.Entity
				b.Entities.Range(func(e *bot.Entity) {
					if e.IsPlayer && strings.EqualFold(e.Name, p.target) {
						cp := *e
						target = &cp
					}
				})
				if target != nil {
					b.WalkToward(target.X, target.Z, 2.5, true)
				} else {
					b.StopMoving()
				}
				continue
			case "patrol":
				dest := p.points[waypoint]
				if dest.distance(s) < 1 {
					waypoint = (waypoint + 1) % len(p.points)
					continue
				}
				b.WalkToward(dest.X, dest.Z, 0.35, false)
				continue
			case "guard":
				if home.distance(s) > 6 {
					b.StopMoving()
					b.WalkToward(home.X, home.Z, 1, true)
				} else if id, _ := b.AttackNearestNonPlayer(); id == 0 {
					b.WalkToward(home.X, home.Z, 1, false)
				}
				continue
			case "combat":
				var id int32
				if p.target == "hostile" {
					id, _ = b.AttackNearestNonPlayer()
				} else {
					id, _ = b.AttackNearest()
				}
				if id != 0 {
					continue
				}
			}
			if now.After(nextOp) {
				interval := time.Duration(p.config.IntervalMs) * time.Millisecond
				switch p.name {
				case "chatter":
					if interval == 0 {
						interval = 30 * time.Second
					}
					msg := p.config.Message
					if msg == "" {
						msg = "test-" + b.Username
					}
					if err := b.Chat(msg); err != nil {
						return err
					}
				case "hopper":
					b.Jump()
					if interval == 0 {
						interval = time.Duration(800+rng.Intn(1500)) * time.Millisecond
					}
				case "builder", "digger":
					if interval == 0 {
						interval = 2600 * time.Millisecond
					}
					if !s.OnGround {
						continue
					}
					x, y, z := int32(math.Floor(s.X)), int32(math.Floor(s.Y))-1, int32(math.Floor(s.Z))
					dir := rng.Intn(4)
					x += []int32{-1, 1, 0, 0}[dir]
					z += []int32{0, 0, -1, 1}[dir]
					if p.name == "builder" {
						if err := b.PlaceBlock(x, y, z, 1); err != nil {
							return err
						}
					} else {
						b.StopMoving()
						if err := b.DigContext(ctx, x, y, z, 1, 1100*time.Millisecond); err != nil {
							return err
						}
					}
				}
				nextOp = now.Add(max(interval, 500*time.Millisecond))
			}
			free := p.name == "wander" && !p.stationary
			stuck := free && progress.stalled(now, s, !rest)
			arrived := free && !rest && math.Hypot(s.X-goal.X, s.Z-goal.Z) < .36
			if now.After(nextGoal) || initial.PoseSeq != s.PoseSeq || stuck || arrived {
				initial = s
				rest = !stuck && rng.Float64() < 0.2
				sprint = rng.Float64() < 0.3
				angle := rng.Float64() * 2 * math.Pi
				if p.config.Spread && !stuck {
					angle = float64(seed%100003)*2.399963 + (rng.Float64()-.5)*1.4
				}
				if free && !rest {
					x, z := b.WanderTarget(angle)
					goal = point{x, s.Y, z}
					if math.Hypot(s.X-x, s.Z-z) < .36 {
						rest = true
					}
				} else {
					goal = point{s.X + math.Sin(angle)*12, s.Y, s.Z + math.Cos(angle)*12}
				}
				nextGoal = now.Add(time.Duration(800+rng.Intn(2200)) * time.Millisecond)
			}
			if p.name == "wander" {
				if rest || p.stationary {
					b.StopMoving()
				} else {
					b.WanderToward(goal.X, goal.Z, .35, sprint)
				}
			} else if !rest && !p.stationary {
				b.WalkToward(goal.X, goal.Z, .35, sprint)
			}
		}
	}
}

// 编排阶段按真实经过时间驱动：阶段内持续运行子行为，到期即取消旧行为并切换。
func runOrchestrated(ctx context.Context, b *bot.Bot, p behaviorPlan, events behaviorEventSink, report func(error)) error {
	for {
		for index, phase := range p.phases {
			if events != nil {
				events("orchestration-phase", map[string]any{"phaseIndex": index, "behavior": phase.name})
			}
			hold := !p.config.Loop && index == len(p.phases)-1
			if err := runOrchestrationPhase(ctx, b, phase, events, report, hold); err != nil {
				return err
			}
		}
		if !p.config.Loop {
			return nil
		}
	}
}

func runOrchestrationPhase(ctx context.Context, b *bot.Bot, phase behaviorPlan, events behaviorEventSink, report func(error), hold bool) error {
	phaseCtx, cancel := context.WithCancel(ctx)
	errCh := make(chan error, 1)
	drained := false
	go func() {
		errCh <- runBehavior(phaseCtx, b, phase, events, report)
	}()
	var timer *time.Timer
	var expired <-chan time.Time
	if !hold {
		timer = time.NewTimer(phase.duration)
		expired = timer.C
	}
	defer func() {
		cancel()
		if timer != nil {
			timer.Stop()
		}
		if !drained {
			<-errCh
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.Done():
		return nil
	case err := <-errCh:
		drained = true
		if err != nil && err != context.Canceled && err != context.DeadlineExceeded {
			return err
		}
		// 子行为提前自然结束（如 idle/custom 非循环）时，阶段仍持续到配置时长。
		if hold {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-b.Done():
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.Done():
			return nil
		case <-expired:
			return nil
		}
	case <-expired:
		return nil
	}
}

func runOperation(ctx context.Context, b *bot.Bot, op operation) error {
	if err := op.validate(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.Done():
		return fmt.Errorf("连接已关闭")
	default:
	}
	duration := time.Duration(op.Duration) * time.Millisecond
	if op.DurationMS > 0 {
		duration = time.Duration(op.DurationMS) * time.Millisecond
	}
	switch op.kind() {
	case "chat":
		return b.Chat(op.Message)
	case "command":
		return b.Command(op.Command)
	case "log":
		return nil
	case "wait":
		if duration == 0 {
			duration = time.Second
		}
		return pause(ctx, b, duration)
	case "move":
		timeout := time.Duration(op.Timeout) * time.Millisecond
		if timeout == 0 {
			timeout = 30 * time.Second
		}
		radius := op.Radius
		if radius <= 0 {
			radius = .6
		}
		move, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		defer b.StopMoving()
		request, _ := op.actionRequest()
		for op.Pos.distance(b.State()) > radius {
			request.Radius = radius / 2
			if err := b.ExecuteAction(move, request); err != nil {
				return err
			}
			if err := pause(move, b, 50*time.Millisecond); err != nil {
				return err
			}
		}
		return nil
	case "jump":
		if !b.Jump() {
			return fmt.Errorf("玩家尚未落地")
		}
	case "move_to":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "look", "look_move":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "switch_item":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "swing":
		return b.SwingArm()
	case "attack":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "interact_entity":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "use_item":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "respawn":
		request, _ := op.actionRequest()
		return b.ExecuteAction(ctx, request)
	case "click_slot":
		request, _ := op.actionRequest()
		request.WindowID = uint8(b.WindowID())
		return b.ExecuteAction(ctx, request)
	case "close_window":
		request, _ := op.actionRequest()
		request.WindowID = uint8(b.WindowID())
		return b.ExecuteAction(ctx, request)
	case "wait_window":
		timeout := time.Duration(op.Timeout) * time.Millisecond
		if timeout == 0 {
			timeout = 5 * time.Second
		}
		wait, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		for b.WindowID() == 0 {
			if err := pause(wait, b, 50*time.Millisecond); err != nil {
				return err
			}
		}
	case "interact", "place", "dig":
		if op.Pos.distance(b.State()) > 5 {
			return fmt.Errorf("方块超出操作距离")
		}
		request, _ := op.actionRequest()
		if op.kind() == "dig" {
			if duration == 0 {
				duration = 1100 * time.Millisecond
			}
			request.DurationMS = duration.Milliseconds()
			if err := b.ExecuteAction(ctx, request); err != nil {
				return err
			}
			return nil
		}
		return b.ExecuteAction(ctx, request)
	}
	return nil
}
