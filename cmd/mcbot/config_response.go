package main

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/session"
)

type responseRoute struct{ source, channel string }

type responseTicket struct {
	plan     *responsePlan
	cursor   uint64
	token    string
	deadline int64
	// 以下状态均由收件箱的锁保护，消费和截止判定必须看到同一份快照。
	decoding int
	result   *responseResult
}

func (t *responseTicket) eligible(seq uint64, now int64) bool {
	return seq > t.cursor && now < t.deadline
}

// 每个连接有自己的游标与等待表。回调仅投递首个匹配结果，动作线程才能更新变量。
// 不累计事件历史，也不在锁内执行命令或调用调度器。
type responseInbox struct {
	generation int64
	cursor     atomic.Uint64
	mu         sync.Mutex
	waiting    map[responseRoute]map[*responseTicket]struct{}
}

func newResponseInbox(generation int64) *responseInbox {
	return &responseInbox{generation: generation, waiting: make(map[responseRoute]map[*responseTicket]struct{})}
}

func (p *responsePlan) route() responseRoute { return responseRoute{p.Source, p.Channel} }

func (in *responseInbox) register(p *responsePlan, ctx *scenarioActionContext) *responseTicket {
	in.mu.Lock()
	defer in.mu.Unlock()
	t := &responseTicket{plan: p, cursor: in.cursor.Load(), deadline: ctx.Deadline}
	if p.template.correlated {
		t.token = ctx.ActionRunID
	}
	key := p.route()
	if in.waiting[key] == nil {
		in.waiting[key] = make(map[*responseTicket]struct{})
	}
	in.waiting[key][t] = struct{}{}
	return t
}

func (in *responseInbox) remove(t *responseTicket) {
	in.mu.Lock()
	defer in.mu.Unlock()
	key := t.plan.route()
	delete(in.waiting[key], t)
	if len(in.waiting[key]) == 0 {
		delete(in.waiting, key)
	}
}

func (in *responseInbox) snapshot(t *responseTicket) (*responseResult, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	return t.result, t.decoding > 0
}

func (in *responseInbox) publish(generation int64, route responseRoute, now int64, decode func() (responseEvent, bool)) {
	if generation != in.generation {
		return
	}
	seq := in.cursor.Add(1)
	in.mu.Lock()
	// 在解码前登记已到达的候选帧。截止后不再接收新帧，取消可直接移除等待。
	active := false
	for t := range in.waiting[route] {
		if t.eligible(seq, now) {
			t.decoding++
			active = true
		}
	}
	in.mu.Unlock()
	if !active {
		return
	}
	event, ok := decode()
	in.mu.Lock()
	defer in.mu.Unlock()
	pending := in.waiting[route]
	for ticket := range pending {
		if !ticket.eligible(seq, now) {
			continue
		}
		ticket.decoding--
		if !ok || ticket.token != event.token {
			continue
		}
		if result, match := ticket.plan.selectEvent(event); match {
			delete(pending, ticket)
			ticket.result = &result
		}
	}
	if len(pending) == 0 {
		delete(in.waiting, route)
	}
}

func (in *responseInbox) attach(b *bot.Bot, plans map[string]*responsePlan) {
	gen := in.generation
	for _, p := range plans {
		switch p.Source {
		case "payload":
			b.OnPayload = func(channel string, data []byte) {
				in.publish(gen, responseRoute{"payload", channel}, time.Now().UnixMilli(), func() (responseEvent, bool) {
					return payloadEvent(data)
				})
			}
		case "message":
			b.OnSystemMessage = func(text string) {
				in.publish(gen, responseRoute{source: "message"}, time.Now().UnixMilli(), func() (responseEvent, bool) {
					id, body, ok := strings.Cut(text, " ")
					return responseEvent{token: id, fields: map[string]responseValue{"text": scalarValue(body)}}, ok
				})
			}
		case "block_change":
			b.OnBlockChange = func(x, y, z int32, state int64) {
				in.publish(gen, responseRoute{source: "block_change"}, time.Now().UnixMilli(), func() (responseEvent, bool) {
					return responseEvent{fields: map[string]responseValue{
						"x": integerField(int64(x)), "y": integerField(int64(y)), "z": integerField(int64(z)), "state": integerField(state),
					}}, true
				})
			}
		case "position":
			b.OnPositionCorrection = func(p session.PlayerPose) {
				in.publish(gen, responseRoute{source: "position"}, time.Now().UnixMilli(), func() (responseEvent, bool) {
					return responseEvent{fields: map[string]responseValue{
						"x": decimalField(p.X, 64), "y": decimalField(p.Y, 64), "z": decimalField(p.Z, 64),
						"yaw": decimalField(float64(p.Yaw), 32), "pitch": decimalField(float64(p.Pitch), 32),
					}}, true
				})
			}
		}
	}
}

func integerField(n int64) responseValue { return responseValue{"integer", strconv.FormatInt(n, 10)} }
func decimalField(n float64, bits int) responseValue {
	return scalarValue(json.Number(strconv.FormatFloat(n, 'f', -1, bits)))
}

type responseAction struct {
	exec   *fileExecution
	plan   *responsePlan
	ticket *responseTicket
}

func (a *responseAction) start(ctx *scenarioActionContext) scenarioActionResult {
	return a.tick(ctx, ctx.StartedAt)
}

func (a *responseAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	e := a.exec
	if a.ticket == nil {
		if now >= ctx.Deadline || !ctx.Capabilities.isSpawned() {
			return actionRunning(nil, "")
		}
		if e.inbox == nil || ctx.Generation != e.inbox.generation {
			return actionFailed("DISCONNECTED", "等待所属连接已失效", nil)
		}
		var command string
		if a.plan.Request != "" {
			var ok bool
			command, ok = a.plan.template.bind(e.captured, ctx.ActionRunID)
			if !ok {
				return e.responseError(ctx, "RESPONSE_BINDING", ".request")
			}
		}
		// 先登记再提交，发送函数返回之前同步到达的首条响应也能保留。
		a.ticket = e.inbox.register(a.plan, ctx)
		if command != "" {
			if a.plan.template.correlated && e.member != nil {
				if e.sentRequests == nil {
					e.sentRequests = make(map[string]bool)
				}
				e.sentRequests[ctx.ActionRunID] = true
			}
			if e.session != nil {
				e.session.committed.Store(true)
			}
			if err := ctx.Capabilities.chat(command); err != nil {
				return actionFailed(structuredErrorCode(err), "请求发送失败", nil)
			}
		}
	}
	result, decoding := e.inbox.snapshot(a.ticket)
	if result == nil {
		return scenarioActionResult{State: "running", pendingResponse: decoding}
	}
	if result.code != "" {
		return e.responseError(ctx, result.code, result.field)
	}
	if e.captured == nil {
		e.captured = make(fileVariables)
	}
	maps.Copy(e.captured, result.values)
	return actionSucceeded(nil)
}

func (a *responseAction) cancel(*scenarioActionContext, string) { a.dispose() }
func (a *responseAction) dispose() {
	if a.ticket != nil {
		a.exec.inbox.remove(a.ticket)
		a.ticket = nil
	}
}

func (e *fileExecution) responseError(ctx *scenarioActionContext, code, field string) scenarioActionResult {
	if e.failureAt == "" {
		e.failureAt = e.group.Sources[ctx.Step.ID] + field
	}
	return actionFailed(code, "响应字段或参数绑定无效", nil)
}

// 动作工厂返回失败动作以复用现有终态、父级取消和错误归类。
type bindingFailure struct {
	exec  *fileExecution
	field string
}

func (a *bindingFailure) start(ctx *scenarioActionContext) scenarioActionResult {
	return a.exec.responseError(ctx, "RESPONSE_BINDING", a.field)
}
func (a *bindingFailure) tick(ctx *scenarioActionContext, _ int64) scenarioActionResult {
	return a.start(ctx)
}
func (*bindingFailure) cancel(*scenarioActionContext, string) {}
func (*bindingFailure) dispose()                              {}
