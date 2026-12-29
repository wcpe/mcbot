package main

import (
	"sync"
	"sync/atomic"
)

// 每次执行的每个组单独创建。相同的业务 key 在不同片段调用、分支或重复轮次不能共享到达记录。
type barrierRoundID struct {
	key       string
	step      string
	iteration string
}

type groupBarriers struct {
	mu      sync.Mutex
	current []*fileSession
	rounds  map[barrierRoundID]*groupRound
}

type groupRound struct {
	deadline  int64
	arrivals  map[int]*fileSession
	state     barrierState
	releaseAt int64
}

type fileSession struct {
	group      *groupBarriers
	member     int
	generation int64
	done       <-chan struct{}
	// 最后一名到达者可替同轮成员标记放行，业务动作则由本连接标记。
	committed atomic.Bool
}

func newGroupBarriers(members int) *groupBarriers {
	return &groupBarriers{current: make([]*fileSession, members), rounds: make(map[barrierRoundID]*groupRound)}
}

func (g *groupBarriers) join(member int, generation int64, done <-chan struct{}) *fileSession {
	s := &fileSession{group: g, member: member, generation: generation, done: done}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.current[member] = s
	return s
}

func (s *fileSession) connected() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *fileSession) leave() {
	g := s.group
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current[s.member] == s {
		g.current[s.member] = nil
	}
}

type barrierState uint8

const (
	barrierWaiting barrierState = iota
	barrierReleased
	barrierExpired
	barrierDeparted
)

// 按到达成员中最早的截止时间判定，重入不会续期。只在新成员到达时核对在线代次。
// 已达标的轮次保留放行决定，迟到成员可以通过，不得挪用到下一轮。
func (g *groupBarriers) arrive(s *fileSession, id barrierRoundID, required int, now, deadline int64) (barrierState, int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current[s.member] != s || !s.connected() {
		return barrierDeparted, 0
	}
	r := g.rounds[id]
	if r == nil {
		r = &groupRound{deadline: deadline, arrivals: make(map[int]*fileSession)}
		g.rounds[id] = r
	}
	switch r.state {
	case barrierReleased:
		s.committed.Store(true)
		return barrierReleased, r.releaseAt
	case barrierExpired:
		return barrierExpired, 0
	}
	r.deadline = min(r.deadline, deadline)
	if now >= r.deadline {
		// 不同调度线程的时钟事件可能乱序到达，超时后不再接受迟到的旧事件。
		r.state = barrierExpired
		r.arrivals = nil
		return barrierExpired, 0
	}
	if r.arrivals[s.member] == s {
		return barrierWaiting, 0
	}
	for member, other := range r.arrivals {
		if g.current[member] != other || !other.connected() {
			delete(r.arrivals, member)
		}
	}
	r.arrivals[s.member] = s
	if len(r.arrivals) < required {
		return barrierWaiting, 0
	}
	// 放行和禁止重入必须在同一个临界区完成，不能等各成员的下一拍。
	for _, arrived := range r.arrivals {
		arrived.committed.Store(true)
	}
	r.state, r.releaseAt = barrierReleased, now
	r.arrivals = nil
	return barrierReleased, now
}

func (g *groupBarriers) withdraw(s *fileSession, id barrierRoundID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.rounds[id]; r != nil && r.arrivals[s.member] == s {
		delete(r.arrivals, s.member)
	}
}

// 将单进程的协调结果交给原有 barrier 动作处理。只有实际出生后才能计入人数。
// 不启动新的计时线程，也不在持有组锁时回调其他 Bot 的 runner。
type fileBarrierAction struct {
	action   barrierAction
	session  *fileSession
	id       barrierRoundID
	required int
}

func (a *fileBarrierAction) start(ctx *scenarioActionContext) scenarioActionResult {
	result := a.action.start(ctx)
	if result.State != "running" {
		return result
	}
	return a.tick(ctx, ctx.StartedAt)
}

func (a *fileBarrierAction) tick(ctx *scenarioActionContext, now int64) scenarioActionResult {
	if !ctx.Capabilities.isSpawned() {
		return a.action.tick(ctx, now)
	}
	s := a.session
	state, at := s.group.arrive(s, a.id, a.required, now, ctx.Deadline)
	switch state {
	case barrierDeparted:
		return actionFailed("DISCONNECTED", "屏障成员已离线", nil)
	case barrierExpired:
		return actionFailed("BARRIER_TIMEOUT", "屏障超过约定时限", nil)
	case barrierReleased:
		decision := actionSignal{Type: "barrier-release", payload: map[string]any{"round": ctx.Attempt, "releaseAtUnixMs": at}}
		if !a.action.signal(ctx, decision).SignalAccepted {
			return actionFailed("BARRIER_TIMEOUT", "屏障未在截止前放行", nil)
		}
	}
	return a.action.tick(ctx, now)
}

func (a *fileBarrierAction) cancel(ctx *scenarioActionContext, reason string) {
	a.action.cancel(ctx, reason)
	a.session.group.withdraw(a.session, a.id)
}

func (a *fileBarrierAction) dispose() {
	a.session.group.withdraw(a.session, a.id)
	a.action.dispose()
}
