package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// 只编译直线动作。收尾不依赖可能没有捕获成功的字段，也不能再次进入屏障或重试。
func (b *stepBuilder) finalSteps(phase string, raw []json.RawMessage) (*scenarioPlan, *configError) {
	if len(raw) == 0 {
		return nil, nil
	}
	plan := &scenarioPlan{Key: b.group.Scenario.Key, Percent: 100, index: make(map[string]int)}
	for i, data := range raw {
		at := fmt.Sprintf("$.scenario.%s[%d]", phase, i)
		var binding boundStep
		step, problem := binding.prepare(b, data, at)
		if problem != nil {
			return nil, problem
		}
		// 保留前缀防止与主场景、片段展开或重复步骤的内部标识冲突。
		step.ID = "@" + phase + "." + step.ID
		if _, dup := plan.index[step.ID]; dup {
			return nil, invalidConfig(at+".id", "收尾步骤标识重复")
		}
		plan.index[step.ID] = i
		plan.Steps = append(plan.Steps, step)
		b.group.Sources[step.ID] = at
	}
	return plan, nil
}

// 每名成员仅由最终连接的执行线程进入一次。信号处理和断线回调只通知停止，不另起一轮清理。
func (e *fileExecution) finalize(ctx context.Context, primary *configError) *configError {
	if e.group.onFailure != nil && primary != nil && primary.Code != "RUN_CANCELLED" {
		deadline := ctx
		if e.group.cleanup != nil {
			var release context.CancelFunc
			end, _ := ctx.Deadline()
			deadline, release = context.WithTimeout(ctx, time.Until(end)/2)
			defer release()
		}
		e.finalPhase(deadline, "onFailure", e.group.onFailure, &e.member.OnFailure)
	}
	if e.group.cleanup != nil {
		cleanup := e.finalPhase(ctx, "cleanup", e.group.cleanup, &e.member.Cleanup)
		if primary == nil {
			return cleanup
		}
	}
	return primary
}

func (e *fileExecution) finalPhase(ctx context.Context, phase string, plan *scenarioPlan, out *phaseSummary) *configError {
	at := "$.scenario." + phase
	if ctx.Err() == nil && !e.session.connected() {
		out.Status, out.Code, out.At = "unavailable", "DISCONNECTED", at
		return &configError{out.Code, at, "连接已结束，无法执行收尾步骤"}
	}
	// 每个阶段独立记录错误，不能复用主场景的错误位置和绑定值。
	child := fileExecution{group: e.group, session: e.session, options: e.options, member: e.member, phase: phase, botNumber: e.botNumber}
	problem := child.drivePhase(ctx, plan)
	if ctx.Err() != nil {
		code := "CLEANUP_TIMEOUT"
		if phase == "onFailure" {
			code = "FAILURE_TIMEOUT"
		}
		problem = &configError{code, at, "收尾超过时限"}
	}
	out.finish(problem)
	return problem
}
