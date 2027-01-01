package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/mcbot/bot"
)

func validReconnect(c ipcCommand) bool {
	r := c.Reconnect
	return r.MaxAttempts >= 1 && r.MaxAttempts <= 10 && r.DelayMS >= 0 && r.DelayMS <= 86400000 &&
		strings.TrimSpace(c.ID) != "" && len(c.ID) <= ipcMaxSubscriptionIDBytes &&
		strings.TrimSpace(c.RequestID) != "" && len(c.RequestID) <= ipcMaxSubscriptionIDBytes &&
		(c.Cmd == "spawn" && c.LifecycleEvents || c.Cmd == "disconnect" && c.Generation != 0)
}

// 一个身份只拥有一个可取消的重连任务。控制循环独占身份表，网络协程只发布本代连接。
// 只保留创建参数，不持有可能带大段动作数据的原始命令。
type ipcPlayer struct {
	p          *processControl
	s          *ipcSession
	join       ipcCommand
	cancel     context.CancelFunc
	done       chan struct{}
	mu         sync.Mutex
	active     *ipcBot
	generation uint64
	attempt    int
	recovery   *ipcRecovery
}

func (p *processControl) startPlayer(parent context.Context, s *ipcSession, c ipcCommand, previous *ipcPlayer) *ipcPlayer {
	u := &ipcPlayer{p: p, s: s, recovery: &ipcRecovery{}}
	if previous == nil {
		u.join = ipcCommand{Cmd: "spawn", ID: c.ID, Addr: c.Addr, Username: c.Username, Loader: c.Loader, Mods: append([]string(nil), c.Mods...), ModChannels: append([]string(nil), c.ModChannels...), GameProtocol: c.EffectiveGameProtocol(), MoveHz: c.MoveHz, LifecycleEvents: c.LifecycleEvents, RequestID: c.RequestID, Reconnect: c.Reconnect}
	} else {
		u.recovery = previous.recovery
		u.join = previous.join
		u.join.LifecycleEvents = true
		u.join.RequestID, u.join.Reconnect = c.RequestID, c.Reconnect
		u.generation = c.Generation
	}
	if c.Reconnect == nil {
		x, _ := p.connect(p.ctx, s, u.join, false, 0, u)
		if x == nil {
			return nil
		}
		return u
	}
	ctx, cancel := context.WithCancel(parent)
	u.cancel = cancel
	u.done = make(chan struct{})
	go u.recoverConnection(ctx, previous != nil)
	return u
}

func (u *ipcPlayer) retire() {
	select {
	case u.s.retired <- u:
	case <-u.p.ctx.Done():
	}
}

func (u *ipcPlayer) current() *ipcBot {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.active != nil {
		select {
		case <-u.active.b.Done():
			return nil
		default:
		}
	}
	return u.active
}

func (u *ipcPlayer) finished() bool {
	if u.done != nil {
		select {
		case <-u.done:
		default:
			return false
		}
	}
	u.mu.Lock()
	x := u.active
	u.mu.Unlock()
	if x == nil {
		return true
	}
	select {
	case <-x.b.Done():
		<-x.done
		return true
	default:
		return false
	}
}

func (u *ipcPlayer) stop() {
	u.mu.Lock()
	if u.cancel != nil {
		u.cancel()
	}
	x := u.active
	u.mu.Unlock()
	if x != nil {
		x.stop()
	}
}

func (u *ipcPlayer) wait() {
	if u.done != nil {
		<-u.done
	}
	u.mu.Lock()
	x := u.active
	u.mu.Unlock()
	if x != nil {
		<-x.done
	}
}

func (u *ipcPlayer) leave(c ipcCommand) bool {
	u.mu.Lock()
	gen := u.generation
	if c.Generation != 0 && c.Generation != gen {
		u.mu.Unlock()
		u.p.emit(ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, Generation: gen, ErrorCode: "ipc_generation_mismatch", Error: "离场指定的连接代次已失效"})
		return false
	}
	x := u.active
	if c.Reconnect != nil && x == nil {
		u.mu.Unlock()
		u.p.emit(ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: bot.ActionErrorNotConnected, Error: "机器人未连接"})
		return false
	}
	if u.cancel != nil {
		u.cancel()
	}
	u.mu.Unlock()
	if x != nil {
		x.stop()
	}
	u.wait()
	return true
}

func (u *ipcPlayer) dialing(generation uint64) {
	u.mu.Lock()
	u.generation = generation
	u.mu.Unlock()
	if u.attempt > 0 {
		u.event("connecting", "", "")
	}
}

func (u *ipcPlayer) event(status, reason, code string) {
	u.p.emit(ipcEvent{Event: "reconnect", ID: u.join.ID, RequestID: u.join.RequestID, Generation: u.generation, Attempt: u.attempt,
		Status: status, Reason: reason, ErrorCode: code, Terminal: status != "waiting" && status != "connecting"})
}

func waitReconnect(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// 延迟从旧连接完成清理后起算。登录和配置沿用连接时限，进入 play 后还要等有效位置。
// 首次出生成功即消费整份策略，后续断线不续期。明确拒绝和踢出不作为可恢复网络中断。
func (u *ipcPlayer) recoverConnection(ctx context.Context, planned bool) {
	defer u.retire()
	defer close(u.done)
	defer u.cancel()
	defer func() {
		if recover() != nil {
			if x := u.current(); x != nil {
				x.close()
			}
			u.event("failed", "internal_error", "RECONNECT_FAILED")
		}
	}()
	policy := u.join.Reconnect
	reason := "disconnect"
	retry := planned
	for ctx.Err() == nil {
		if retry {
			if u.attempt >= policy.MaxAttempts {
				u.event("failed", reason, "RECONNECT_EXHAUSTED")
				return
			}
			u.attempt++
			u.event("waiting", reason, "")
			if !waitReconnect(ctx, time.Duration(policy.DelayMS)*time.Millisecond) {
				break
			}
		}
		x, ev := u.p.connect(ctx, u.s, u.join, false, 0, u)
		if x == nil {
			if ctx.Err() != nil {
				break
			}
			reason = ev.Reason
			if reason == "" {
				reason = ev.ErrorCode
			}
			if !ev.Retryable {
				u.event("failed", reason, ev.ErrorCode)
				return
			}
		} else {
			if retry {
				select {
				case <-x.spawnReady:
				case <-time.After(30 * time.Second):
					x.close()
					reason = "spawn_timeout"
				case <-x.done:
				case <-ctx.Done():
				}
				// 出生事件和断线可能在同一批网络帧中到达，不能因此追加一次拨号。
				select {
				case <-x.spawnReady:
					if ctx.Err() == nil {
						u.event("completed", "spawned", "")
						return
					}
				default:
				}
			}
			select {
			case <-x.done:
			case <-ctx.Done():
				x.close()
			}
			u.mu.Lock()
			u.active = nil
			u.mu.Unlock()
			if ctx.Err() != nil {
				break
			}
			if x.endReason != "disconnect" {
				reason = x.endReason
			}
			if x.endReason == "server_kick" || x.endReason == "internal_error" {
				u.event("failed", reason, "CONNECT_ENDED")
				return
			}
		}
		retry = true
	}
	u.event("cancelled", "disconnect", "CONNECT_CANCELLED")
}
