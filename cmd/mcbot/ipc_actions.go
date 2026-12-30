package main

import (
	"context"
	"sort"
	"sync"
	"time"
)

const (
	ipcActionErrorDuplicateRequest = "DUPLICATE_REQUEST_ID"
	ipcActionErrorRequestNotFound  = "ACTION_REQUEST_NOT_FOUND"
	ipcActionErrorRequestRequired  = "ACTION_REQUEST_ID_REQUIRED"
	ipcActionErrorTimeout          = "ACTION_TIMEOUT"
	ipcActionErrorCancelled        = "ACTION_CANCELLED"
	ipcActionErrorConnectionEnded  = "ACTION_CONNECTION_ENDED"
)

// ipcActionError 是普通 IPC 控制错误，使用稳定的大写错误码供消费端分支处理。
type ipcActionError struct {
	code    string
	message string
}

func (e *ipcActionError) Error() string     { return e.message }
func (e *ipcActionError) ErrorCode() string { return e.code }

type ipcPendingAction struct {
	requestID  string
	action     string
	botID      string
	generation uint64
	cancel     context.CancelFunc
	deadline   time.Time
	timer      *time.Timer
	wait       *ipcMessageWait
}

// ipcActionRegistry 只管理一个 Bot 代次内的动作请求。终态请求会保留墓碑，
// 这样重复 request_id 不会因为原动作刚好完成而被误当作下一次动作。
type ipcActionRegistry struct {
	mu         sync.Mutex
	generation uint64
	pending    map[string]*ipcPendingAction
	terminal   map[string]struct{}
}

func newIPCActionRegistry(generation uint64) *ipcActionRegistry {
	return &ipcActionRegistry{
		generation: generation,
		pending:    make(map[string]*ipcPendingAction),
		terminal:   make(map[string]struct{}),
	}
}

func (r *ipcActionRegistry) begin(action *ipcPendingAction) error {
	if action == nil || action.requestID == "" {
		return &ipcActionError{code: ipcActionErrorRequestRequired, message: "异步动作必须提供 request_id"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if action.generation != r.generation {
		return &ipcActionError{code: ipcActionErrorConnectionEnded, message: "动作连接代次已失效"}
	}
	if _, ok := r.pending[action.requestID]; ok {
		return &ipcActionError{code: ipcActionErrorDuplicateRequest, message: "request_id 已有正在执行的动作"}
	}
	if _, ok := r.terminal[action.requestID]; ok {
		return &ipcActionError{code: ipcActionErrorDuplicateRequest, message: "request_id 已经结束，不能重复使用"}
	}
	r.pending[action.requestID] = action
	return nil
}

func (r *ipcActionRegistry) take(requestID string, generation uint64) (*ipcPendingAction, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if generation != r.generation {
		return nil, false
	}
	action, ok := r.pending[requestID]
	if !ok || action.generation != generation {
		return nil, false
	}
	delete(r.pending, requestID)
	r.terminal[requestID] = struct{}{}
	return action, true
}

func (r *ipcActionRegistry) finish(requestID string, generation uint64) (*ipcPendingAction, bool) {
	return r.take(requestID, generation)
}

func (r *ipcActionRegistry) cancel(requestID string, generation uint64) (*ipcPendingAction, bool) {
	return r.take(requestID, generation)
}

func (r *ipcActionRegistry) cancelAll(generation uint64) []*ipcPendingAction {
	r.mu.Lock()
	defer r.mu.Unlock()
	if generation != r.generation {
		return nil
	}
	ids := make([]string, 0, len(r.pending))
	for requestID := range r.pending {
		ids = append(ids, requestID)
	}
	sort.Strings(ids)
	result := make([]*ipcPendingAction, 0, len(ids))
	for _, requestID := range ids {
		action := r.pending[requestID]
		delete(r.pending, requestID)
		r.terminal[requestID] = struct{}{}
		result = append(result, action)
	}
	return result
}

func (r *ipcActionRegistry) expire(now time.Time, generation uint64) []*ipcPendingAction {
	r.mu.Lock()
	defer r.mu.Unlock()
	if generation != r.generation {
		return nil
	}
	ids := make([]string, 0)
	for requestID, action := range r.pending {
		if !action.deadline.IsZero() && !now.Before(action.deadline) {
			ids = append(ids, requestID)
		}
	}
	sort.Strings(ids)
	result := make([]*ipcPendingAction, 0, len(ids))
	for _, requestID := range ids {
		action := r.pending[requestID]
		delete(r.pending, requestID)
		r.terminal[requestID] = struct{}{}
		result = append(result, action)
	}
	return result
}

func stopIPCActionTimer(action *ipcPendingAction) {
	if action != nil && action.timer != nil {
		action.timer.Stop()
	}
}

func cancelIPCAction(action *ipcPendingAction) {
	if action != nil && action.cancel != nil {
		action.cancel()
	}
}
