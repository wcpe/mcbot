package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/session"
)

// 允许短批次先读到队尾的 quit 或 EOF。队列占满后必须观察消费进度，不能无限等在入队处。
const ipcReadAhead = 32

// 读取端先按输入顺序校验协商状态，只有合法的 quit 才能打断前一个阻塞中的登录。
// 已入队命令的回应交给同一个控制循环按序发出。
type ipcInput struct {
	cmd   ipcCommand
	reply *ipcEvent
	end   *processExit
}

func (s *ipcSession) decode(line []byte) ipcInput {
	var c ipcCommand
	if len(line) == 0 || !utf8.Valid(line) || line[0] != '{' || json.Unmarshal(line, &c) != nil {
		// 合法 JSON 中的某个字段类型错误时，仍可关联其他已成功解码的字符串字段。
		return ipcInput{reply: &ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID,
			ErrorCode: "invalid_json", Error: "命令必须是字段类型正确的 UTF-8 JSON 对象"}}
	}
	if err := s.validate(c); err != nil {
		return ipcInput{reply: err}
	}
	switch c.Cmd {
	case "negotiate":
		ev := s.negotiate(c)
		return ipcInput{reply: &ev}
	case "ping":
		return ipcInput{reply: &ipcEvent{Event: "pong", RequestID: c.RequestID}}
	case "quit":
		return ipcInput{end: &processExit{reason: "quit", requestID: c.RequestID}}
	default:
		return ipcInput{cmd: c}
	}
}

func (p *processControl) readIPC(queue chan<- ipcInput, stopRetries context.CancelFunc) {
	sc := ipcclient.NewCommandScanner(os.Stdin)
	var decoder ipcSession
	busy := false
	end := &processExit{reason: "eof"}
	for p.ctx.Err() == nil && sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		version := decoder.negotiatedVersion
		in := decoder.decode(line)
		if in.end != nil {
			end = in.end
			break
		}
		select {
		case queue <- in:
			busy = false
			continue
		default:
		}
		if !busy {
			select {
			case queue <- in:
				continue
			case <-p.ctx.Done():
				return
			case <-time.After(inputDrainGrace):
				busy = true
			}
		}
		// 未入队的协商不能让后续命令提前使用新版字段。持续满载时不逐条重复等待。
		decoder.negotiatedVersion = version
		p.rejectBusy(in)
	}
	if sc.Err() != nil {
		end = &processExit{reason: "input_error", code: 1, oversized: errors.Is(sc.Err(), ipcclient.ErrFrameTooLarge)}
	}

	stopRetries()
	// 管道常把一整段旧命令和 EOF 一并交付。先按序消费，超过宽限才取消阻塞操作。
	timer := time.AfterFunc(inputDrainGrace, func() { p.stop(end) })
	defer timer.Stop()
	select {
	case queue <- ipcInput{end: end}:
		<-p.ctx.Done()
	case <-p.ctx.Done():
	}
}

// 慢登录只阻塞已入队的命令。新的拒绝通知允许先行返回，输入端继续寻找 quit 或 EOF。
// 若输出也停滞，则触发进程级收尾。持锁检查退出状态以免通知出现在 exiting 之后。
func (p *processControl) rejectBusy(in ipcInput) {
	id, requestID := in.cmd.ID, in.cmd.RequestID
	if in.reply != nil {
		id, requestID = in.reply.ID, in.reply.RequestID
	}
	p.outMu.Lock()
	defer p.outMu.Unlock()
	if p.ctx.Err() == nil {
		p.ipc.pushLocked(ipcEvent{Event: "action_error", ID: id, RequestID: requestID, ErrorCode: "ipc_busy",
			Error: "命令队列已满，本次请求未执行", Retryable: true}, nil)
	}
}

// 已读入但未执行的命令不得在收尾时产生新副作用。校验结果和探活仍可直接交付。
func (p *processControl) drainIPC(queue <-chan ipcInput) {
	for range len(queue) {
		in := <-queue
		switch {
		case in.end != nil:
			return
		case in.reply != nil:
			p.emit(*in.reply)
		default:
			p.emit(ipcEvent{Event: "action_error", ID: in.cmd.ID, RequestID: in.cmd.RequestID,
				ErrorCode: "COMMAND_CANCELLED", Error: "进程正在退出，命令未执行"})
		}
	}
}

func (p *processControl) emit(ev ipcEvent) {
	switch ev.ErrorCode {
	case bot.ActionErrorNotConnected, ipcActionNotReady:
		ev.Retryable = true
	}
	p.outMu.Lock()
	defer p.outMu.Unlock()
	p.ipc.pushLocked(ev, nil)
}

// 仅将约定的分类和固定诊断跨进程传递，底层错误可能包含动作原文或连接参数。
func actionFailure(err error) (code, message string) {
	// 控制层自产的错误只包含固定消息，保留具体的取消、超时或标识冲突原因。
	var control *ipcActionError
	if errors.As(err, &control) {
		return control.code, control.message
	}
	code = structuredErrorCode(err)
	switch code {
	case bot.ActionErrorNotConnected:
		return code, "机器人未连接"
	case bot.ActionErrorInvalidArgument:
		return code, "动作参数无效，请检查范围及目标"
	case bot.ActionErrorUnsupported:
		return code, "不支持该动作"
	case ipcActionNotReady:
		return code, "机器人尚未满足动作条件"
	default:
		return bot.ActionErrorExecutionFailed, "动作执行失败"
	}
}

func (p *processControl) runIPC() int {
	p.ipc = newIPCOutput(p, os.Stdout)
	go p.ipc.run()
	bots := make(map[string]*ipcPlayer)
	session := newIPCSession()
	session.ctx = p.ctx
	session.retired = make(chan *ipcPlayer)
	retryCtx, stopRetries := context.WithCancel(p.ctx)
	defer stopRetries()
	p.emit(ipcEvent{
		Event: "ready", Transport: ipcclient.TransportName, ApplicationVersion: ipcApplicationVersion(),
		SupportedIPCVersions: []int{ipcclient.ProtocolVersion},
	})
	queue := make(chan ipcInput, ipcReadAhead)
	go p.readIPC(queue, stopRetries)
	for p.ctx.Err() == nil {
		var in ipcInput
		select {
		case <-p.ctx.Done():
			continue
		case old := <-session.retired:
			if bots[old.join.ID] == old && old.finished() {
				delete(bots, old.join.ID)
			}
			continue
		case in = <-queue:
		}
		if in.end != nil {
			p.stop(in.end)
			break
		}
		if in.reply != nil {
			if in.reply.Event == "negotiated" {
				session.negotiatedVersion = in.reply.IPCVersion
			}
			p.emit(*in.reply)
			continue
		}
		c := in.cmd
		player := bots[c.ID]
		if player != nil && player.finished() {
			delete(bots, c.ID)
			player = nil
		}
		x := player.current()
		if (c.Cmd == waitMessageCommand || c.Cmd == "cancel" || isPayloadAction(c.Cmd)) && c.Generation != 0 && x != nil && c.Generation != x.generation {
			p.emit(ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, Generation: x.generation,
				ErrorCode: "ipc_generation_mismatch", Error: "命令指定的连接代次已失效"})
			continue
		}
		switch c.Cmd {
		case "subscribe", "unsubscribe":
			p.subscription(c, x)
		case inventoryCommand, inventorySlotCommand:
			p.emit(inventorySnapshot(c, x))
		case ipcStateCommand, ipcSnapshotCommand:
			p.emit(p.stateSnapshot(c, x))
		case "capabilities":
			p.emit(session.capabilities(c, x))
		case "spawn":
			if player != nil {
				p.spawn(session, c, true, 0)
			} else if next := p.startPlayer(retryCtx, session, c, nil); next != nil {
				bots[c.ID] = next
			}
		case "disconnect":
			if player == nil {
				if c.Reconnect != nil || c.Generation != 0 {
					p.emit(ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: bot.ActionErrorNotConnected, Error: "机器人未连接"})
				}
				continue
			}
			if !player.leave(c) {
				continue
			}
			delete(bots, c.ID)
			if c.Reconnect != nil {
				bots[c.ID] = p.startPlayer(retryCtx, session, c, player)
			}
		default:
			report := func(err error) {
				code, message := actionFailure(err)
				p.emit(ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID, ErrorCode: code, Error: message})
			}
			if err := session.runAction(c, x, report); err != nil {
				report(err)
			}
		}
	}

	end := p.exit()
	p.drainIPC(queue)
	if end.reason == "input_error" {
		failure := ipcEvent{Event: "action_error", ErrorCode: end.reason, Error: "无法读取控制管道", Fatal: true}
		if end.oversized {
			failure.Reason, failure.Error = "frame_too_large", "命令超过字节上限"
		}
		p.emit(failure)
	}
	// 先通知所有连接停止，再等待各自的动作终态和断线通知，保证 exiting 是最后一行。
	for _, x := range bots {
		x.stop()
	}
	for _, x := range bots {
		x.wait()
	}
	last := ipcEvent{Event: "exiting", RequestID: end.requestID, Reason: end.reason, Fatal: end.code == 1}
	if session.negotiatedVersion != 0 {
		last.Queue = p.ipc.snapshot()
	}
	p.emit(last)
	select {
	case <-p.ipc.done:
	case <-p.ipc.failed:
	}
	return end.code
}

func (p *processControl) spawn(s *ipcSession, c ipcCommand, duplicate bool, serial uint64) *ipcBot {
	x, _ := p.connect(p.ctx, s, c, duplicate, serial, nil)
	return x
}

func (p *processControl) connect(ctx context.Context, s *ipcSession, c ipcCommand, duplicate bool, serial uint64, owner *ipcPlayer) (*ipcBot, ipcEvent) {
	c.Protocol = c.EffectiveGameProtocol()
	if c.Protocol == 0 {
		c.Protocol = 763
	}
	ev := ipcEvent{Event: "connect_failed", ID: c.ID, RequestID: c.RequestID, GameProtocol: c.Protocol, Terminal: c.LifecycleEvents}
	switch {
	case strings.TrimSpace(c.ID) == "" || !validBotUsername(c.Username) || !validServerAddress(c.Addr) || c.MoveHz < 0 || c.MoveHz > 20:
		ev.ErrorCode, ev.Error = "INVALID_CONFIG", "请检查机器人标识、用户名、地址和频率"
	case duplicate:
		ev.ErrorCode, ev.Error = "DUPLICATE_ID", "机器人标识已被占用"
	default:
		if _, err := s.registry.Load(c.Protocol); err != nil {
			ev.ErrorCode, ev.Error = "game_protocol_unsupported", "无法加载指定游戏协议"
			break
		}
		profile, err := spawnProfile(c)
		if err != nil {
			ev.ErrorCode, ev.Error = "INVALID_CONFIG", "加载器画像无效或与协议不符"
			break
		}
		b := newIPCBot(c, s.registry)
		if profile != nil {
			b.ModProfile(*profile)
		}
		s.generationMu.Lock()
		if serial == 0 {
			s.serial++
			serial = s.serial
		}
		generation := s.connectionGeneration(c.ID, serial, c.LifecycleEvents)
		s.generationMu.Unlock()
		if owner != nil {
			owner.dialing(generation)
		}
		if c.LifecycleEvents {
			ev.Generation, ev.Sequence = generation, 1
			// 登录和配置有不同的成功边界。配置中断时仍须交付登录事实及本代的唯一失败终态。
			b.OnLogin = func() {
				login := ev
				login.Event, login.Terminal = "login", false
				p.emit(login)
				ev.Sequence++
			}
		}
		if err := b.ConnectContext(ctx, c.Addr); err != nil {
			if c.LifecycleEvents && errors.Is(err, session.ErrLoginDisconnected) {
				ev.Reason = "login_rejected"
			}
			if ctx.Err() != nil {
				err = context.Canceled
			}
			ev.ErrorCode, ev.Error, ev.Retryable = connectionFailure(err)
			var transport *net.OpError
			if c.Reconnect != nil && !ev.Retryable && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &transport)) {
				ev.Reason, ev.Retryable = "network_lost", true
			}
			break
		}
		inst := &ipcBot{
			process: p, b: b, done: make(chan struct{}), generation: generation,
			actions: newIPCActionRegistry(generation),
		}
		b.OnWorldReset = inst.worldChanged
		b.OnPlayResume = inst.restoreChannels
		if owner != nil {
			inst.recovery = owner.recovery
			if err := inst.restoreConnection(c.ID); err != nil {
				b.Close()
				ev.ErrorCode, ev.Error, ev.Reason = "RESTORE_FAILED", "无法恢复订阅或频道声明", "restore_failed"
				break
			}
		}
		b.OnBlockChange = inst.blockChanged
		b.OnPositionCorrection = inst.corrected
		b.OnStateChange = inst.stateChanged
		b.OnMessage = inst.receivedMessage
		b.OnPayload = inst.receivedPayload
		inst.trackInventory()
		b.WantMessageComponent = inst.observers.rawMessages.Load
		ev.Event, ev.Generation, ev.Terminal = "connected", generation, false
		if owner != nil {
			inst.retire = owner.retire
			if owner.attempt > 0 {
				inst.spawnReady = make(chan struct{})
				inst.awaitingWorld.Store(true)
			}
			owner.mu.Lock()
			owner.active = inst
			owner.mu.Unlock()
		}
		p.emit(ev)
		go inst.serve(ev)
		return inst, ev
	}
	p.emit(ev)
	return nil, ev
}
