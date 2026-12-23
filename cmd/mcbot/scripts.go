package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/wcpe/mcbot/bot"
)

type scriptProgress struct {
	ScriptID string `json:"scriptId"`
	BotID    string `json:"botId,omitempty"`
	Step     string `json:"step,omitempty"`
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Total    int    `json:"total"`
	Error    string `json:"error,omitempty"`
}

type runningScript struct {
	id        string
	cancel    context.CancelFunc
	done      chan struct{}
	mu        sync.Mutex
	progress  int
	total     int
	cancelled bool
}

func (s *runningScript) setProgress(value int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress = value
	return s.progress
}

func (s *runningScript) currentProgress() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

func (s *runningScript) markCancelled() {
	s.mu.Lock()
	s.cancelled = true
	s.mu.Unlock()
}

func (rt *jmRuntime) activeScriptLocked() *runningScript {
	for _, run := range rt.scripts {
		return run
	}
	return nil
}

// runScript 只做同步准入，脚本步骤异步执行并经 script-progress 上报。
func (rt *jmRuntime) runScript(id string, ids []string, steps []operation) error {
	if id == "" || len(ids) == 0 || len(steps) == 0 || len(steps) > 1024 {
		return fmt.Errorf("脚本需要 ID、目标和 1..1024 个步骤")
	}
	for n, op := range steps {
		if err := op.validate(); err != nil {
			return fmt.Errorf("第 %d 步: %w", n+1, err)
		}
	}

	rt.mu.Lock()
	for _, botID := range ids {
		if instance := rt.bots[botID]; instance != nil && instance.scenario != nil {
			rt.mu.Unlock()
			return newBotError(botID, "fleet_managed", "Fleet 场景 Bot 不接受旧 run-script，请使用 Scenario 动作入口")
		}
	}
	if rt.activeScriptLocked() != nil {
		rt.mu.Unlock()
		return fmt.Errorf("已有脚本正在执行")
	}
	if rt.shuttingDown {
		rt.mu.Unlock()
		return fmt.Errorf("Bot Worker 正在关闭")
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &runningScript{
		id:     id,
		cancel: cancel,
		done:   make(chan struct{}),
		total:  len(steps) * len(ids),
	}
	rt.scripts[id] = run
	targets := make([]*jmBotInstance, 0, len(ids))
	for _, botID := range ids {
		if instance := rt.bots[botID]; instance != nil {
			instance.script = run
			targets = append(targets, instance)
		}
	}
	rt.mu.Unlock()

	for _, instance := range targets {
		rt.mu.Lock()
		b := instance.b
		rt.mu.Unlock()
		if b == nil {
			continue
		}
		instance.ctl.Lock()
		instance.drive.halt()
		instance.ctl.Unlock()
		b.StopMoving()
	}

	go rt.executeScript(ctx, run, ids, steps)
	return nil
}

func (rt *jmRuntime) executeScript(ctx context.Context, run *runningScript, ids []string, steps []operation) {
	defer close(run.done)
	defer run.cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			rt.emitBotErrorDetail("", "", fmt.Sprintf("脚本 %s 异常已隔离: %v", run.id, recovered))
			rt.sink.Progress(scriptProgress{
				ScriptID: run.id, Status: "error", Progress: run.currentProgress(), Total: run.total,
				Error: fmt.Sprintf("脚本异常: %v", recovered),
			})
		}
		rt.mu.Lock()
		instances := make([]*jmBotInstance, 0)
		for _, instance := range rt.bots {
			if instance.script == run {
				instance.script = nil
				instances = append(instances, instance)
			}
		}
		delete(rt.scripts, run.id)
		rt.mu.Unlock()
		for _, instance := range instances {
			rt.restoreBehavior(instance)
		}
	}()

	rt.sink.Progress(scriptProgress{
		ScriptID: run.id, Status: "started", Progress: 0, Total: run.total,
	})

	for _, botID := range ids {
		if ctx.Err() != nil {
			run.markCancelled()
			break
		}
		rt.mu.Lock()
		instance := rt.bots[botID]
		var b *bot.Bot
		if instance != nil && instance.status == "connected" {
			b = instance.b
		}
		rt.mu.Unlock()
		if b == nil {
			rt.emitBotErrorDetail(botID, "", fmt.Sprintf("脚本执行：Bot %s 未连接", botID))
			continue
		}
		for _, op := range steps {
			if ctx.Err() != nil {
				run.markCancelled()
				break
			}
			if err := rt.executeScriptStep(ctx, run, botID, b, op); err != nil {
				if ctx.Err() != nil {
					run.markCancelled()
					break
				}
				rt.sink.Progress(scriptProgress{
					ScriptID: run.id, Status: "error", Progress: run.currentProgress(),
					Total: run.total, Error: err.Error(),
				})
				return
			}
			progress := run.setProgress(run.currentProgress() + 1)
			rt.sink.Progress(scriptProgress{
				ScriptID: run.id, BotID: botID, Step: op.kind(), Status: "running",
				Progress: progress, Total: run.total,
			})
		}
		if ctx.Err() != nil {
			break
		}
	}

	if ctx.Err() != nil {
		run.markCancelled()
	}
	run.mu.Lock()
	cancelled := run.cancelled
	current := run.progress
	run.mu.Unlock()
	if cancelled {
		rt.sink.Progress(scriptProgress{
			ScriptID: run.id, Status: "cancelled", Progress: current, Total: run.total,
		})
		return
	}
	rt.sink.Progress(scriptProgress{
		ScriptID: run.id, Status: "completed", Progress: run.total, Total: run.total,
	})
}

func (rt *jmRuntime) executeScriptStep(
	ctx context.Context,
	run *runningScript,
	botID string,
	b *bot.Bot,
	op operation,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.Done():
		return fmt.Errorf("连接已关闭")
	default:
	}
	switch op.kind() {
	case "chat":
		return b.Chat(op.Message)
	case "command":
		return b.Chat(op.Command)
	case "wait":
		duration := op.DurationMS
		if duration == 0 {
			duration = op.Duration
		}
		if duration == 0 {
			duration = 1000
		}
		return pause(ctx, b, time.Duration(duration)*time.Millisecond)
	case "move":
		if op.Pos == nil {
			return fmt.Errorf("move 缺少坐标")
		}
		radius := op.Radius
		if radius <= 0 {
			radius = .6
		}
		b.WalkToward(op.Pos.X, op.Pos.Z, radius, false)
		return nil
	case "log":
		rt.sink.BotEvent(botID, "script-log", map[string]any{
			"text": op.Text, "scriptId": run.id,
		})
		return nil
	default:
		return runOperation(ctx, b, op)
	}
}

func (rt *jmRuntime) stopScript(id string) error {
	rt.mu.Lock()
	run := rt.activeScriptLocked()
	rt.mu.Unlock()
	if run == nil {
		return fmt.Errorf("脚本不存在或已结束")
	}
	run.markCancelled()
	run.cancel()
	<-run.done
	return nil
}

func (rt *jmRuntime) stopAllScripts() {
	for {
		rt.mu.Lock()
		run := rt.activeScriptLocked()
		rt.mu.Unlock()
		if run == nil {
			return
		}
		run.markCancelled()
		run.cancel()
		<-run.done
	}
}
