package main

import (
	"context"
	"testing"
	"time"
)

func newTestIPCAction(requestID, action string, generation uint64, deadline time.Time) *ipcPendingAction {
	return &ipcPendingAction{
		requestID:  requestID,
		action:     action,
		botID:      "b1",
		generation: generation,
		cancel:     func() {},
		deadline:   deadline,
	}
}

func TestIPCActionRegistryKeepsOutOfOrderTerminalAssociations(t *testing.T) {
	registry := newIPCActionRegistry(7)
	if err := registry.begin(newTestIPCAction("r1", "dig", 7, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if err := registry.begin(newTestIPCAction("r2", "move_to", 7, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if action, ok := registry.finish("r2", 7); !ok || action.requestID != "r2" {
		t.Fatalf("乱序完成未关联到 r2: action=%+v ok=%v", action, ok)
	}
	if action, ok := registry.finish("r1", 7); !ok || action.requestID != "r1" {
		t.Fatalf("乱序完成未关联到 r1: action=%+v ok=%v", action, ok)
	}
	if _, ok := registry.finish("r2", 7); ok {
		t.Fatal("同一请求的迟到完成不应再次取得终态")
	}
	if err := registry.begin(newTestIPCAction("r1", "dig", 7, time.Time{})); err == nil || err.(*ipcActionError).code != ipcActionErrorDuplicateRequest {
		t.Fatalf("重复 request_id 未被确定拒绝: %v", err)
	}
}

func TestIPCActionRegistryUsesControlledDeadlineAndCancelRace(t *testing.T) {
	base := time.Unix(100, 0)
	registry := newIPCActionRegistry(3)
	if err := registry.begin(newTestIPCAction("slow", "dig", 3, base.Add(time.Second))); err != nil {
		t.Fatal(err)
	}
	if expired := registry.expire(base.Add(999*time.Millisecond), 3); len(expired) != 0 {
		t.Fatalf("截止时间前不应超时: %+v", expired)
	}
	if expired := registry.expire(base.Add(time.Second), 3); len(expired) != 1 || expired[0].requestID != "slow" {
		t.Fatalf("截止时间未准确摘除请求: %+v", expired)
	}
	if _, ok := registry.cancel("slow", 3); ok {
		t.Fatal("超时终态之后取消不应再次取得请求")
	}

	if err := registry.begin(newTestIPCAction("cancel-me", "behave", 3, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.cancel("cancel-me", 3); !ok {
		t.Fatal("取消应摘除等待请求")
	}
	if _, ok := registry.finish("cancel-me", 3); ok {
		t.Fatal("取消之后的迟到完成不应产生第二个终态")
	}
	if expired := registry.expire(base.Add(time.Hour), 3); len(expired) != 0 {
		t.Fatal("取消之后不应被截止时间再次选中")
	}
}

func TestIPCActionRegistryRejectsOldGenerationEvents(t *testing.T) {
	registry := newIPCActionRegistry(12)
	action := newTestIPCAction("old", "move", 11, time.Time{})
	if err := registry.begin(action); err == nil {
		t.Fatal("旧连接代次不应注册到新 registry")
	}
	if err := registry.begin(newTestIPCAction("current", "move", 12, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.finish("current", 11); ok {
		t.Fatal("旧代次事件不应完成当前请求")
	}
	if _, ok := registry.finish("current", 12); !ok {
		t.Fatal("当前代次事件应能完成当前请求")
	}
}

func TestIPCActionRegistryCancelDoesNotDependOnContextCompletion(t *testing.T) {
	registry := newIPCActionRegistry(1)
	ctx, cancel := context.WithCancel(context.Background())
	action := newTestIPCAction("r1", "dig", 1, time.Time{})
	action.cancel = cancel
	if err := registry.begin(action); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.cancel("r1", 1); !ok {
		t.Fatal("取消应先取得请求")
	}
	cancel()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("取消回调没有释放动作上下文")
	}
	if _, ok := registry.finish("r1", 1); ok {
		t.Fatal("上下文迟到完成不应产生重复终态")
	}
}
