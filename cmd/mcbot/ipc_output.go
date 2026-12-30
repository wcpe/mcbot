package main

import (
	"container/list"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
)

const (
	ipcControlFrames = 128
	ipcControlBytes  = 4 << 20
	ipcOutputGrace   = time.Second
)

type ipcFrame struct {
	line []byte
	last bool
}

// 只有写协程接触 stdout。控制回应按顺序保留，遥测只占每个订阅的一个位置。
// mu 只保护队列与订阅索引，收包回调不会在这把锁上等待编码、管道或空位。
type ipcOutput struct {
	process *processControl
	dst     io.Writer
	wake    chan struct{}
	space   chan struct{}
	done    chan struct{}
	failed  chan struct{}
	failure atomic.Pointer[processExit]

	mu            sync.Mutex
	control       chan ipcFrame
	bytes         int
	telemetry     list.List
	subscriptions int
	stats         ipcclient.QueueStats
}

func newIPCOutput(p *processControl, dst io.Writer) *ipcOutput {
	return &ipcOutput{
		process: p, dst: dst, control: make(chan ipcFrame, ipcControlFrames),
		wake: make(chan struct{}, 1), space: make(chan struct{}, 1),
		done: make(chan struct{}), failed: make(chan struct{}),
	}
}

func signalIPC(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (q *ipcOutput) fail(reason string) {
	exit := &processExit{reason: reason, code: 1}
	if q.failure.CompareAndSwap(nil, exit) {
		q.process.outputFailed.Store(true)
		q.process.stop(exit)
		close(q.failed)
	}
}

func (q *ipcOutput) encode(ev ipcEvent) []byte {
	data, err := json.Marshal(ev)
	if err != nil {
		q.fail("output_error")
		return nil
	}
	if len(data) > ipcclient.MaxEventBytes {
		q.fail("output_frame_too_large")
		return nil
	}
	return append(data, '\n')
}

// 同一条队列保证订阅消息不会越过订阅回执、取消回执或断线终态。调用方持有 q.mu。
func (q *ipcOutput) enqueueLocked(frame ipcFrame) {
	q.control <- frame
	q.bytes += len(frame.line)
	q.stats.PeakControlFrames = max(q.stats.PeakControlFrames, len(q.control))
	q.stats.PeakControlBytes = max(q.stats.PeakControlBytes, q.bytes)
}

// 控制端的生产者共用 outMu，最多只有一条编码后的控制帧在等空位。
// 订阅登记和回执入队必须是原子操作，否则首个样本可能早于 subscribed。
func (q *ipcOutput) pushLocked(ev ipcEvent, add *ipcSubscription) {
	if q.failure.Load() != nil {
		return
	}
	frame := ipcFrame{line: q.encode(ev), last: ev.Event == "exiting"}
	if frame.line == nil {
		return
	}
	var timer *time.Timer
	for q.failure.Load() == nil {
		q.mu.Lock()
		if len(q.control) < cap(q.control) && q.bytes+len(frame.line) <= ipcControlBytes {
			q.enqueueLocked(frame)
			if add != nil {
				q.attachLocked(add)
			}
			q.mu.Unlock()
			signalIPC(q.wake)
			return
		}
		q.mu.Unlock()
		if timer == nil {
			timer = time.NewTimer(ipcOutputGrace)
			defer timer.Stop()
		}
		select {
		case <-q.space:
		case <-q.failed:
			return
		case <-timer.C:
			q.fail("output_overflow")
			return
		}
	}
}

func (q *ipcOutput) next() ipcFrame {
	q.mu.Lock()
	if len(q.control) > 0 {
		frame := <-q.control
		q.bytes -= len(frame.line)
		q.mu.Unlock()
		signalIPC(q.space)
		return frame
	}
	if first := q.telemetry.Front(); first != nil {
		sub := first.Value.(*ipcSubscription)
		q.telemetry.Remove(first)
		sub.pending = nil
		ev := sub.event()
		q.mu.Unlock()
		return ipcFrame{line: q.encode(ev)}
	}
	q.mu.Unlock()
	return ipcFrame{}
}

func (q *ipcOutput) run() {
	defer close(q.done)
	for q.failure.Load() == nil {
		frame := q.next()
		if frame.line == nil {
			select {
			case <-q.failed:
				return
			case <-q.wake:
				continue
			}
		}
		// 管道不一定支持写截止时间。即使本次 Write 永远不返回，主进程也能限时清理。
		timer := time.AfterFunc(ipcOutputGrace, func() { q.fail("output_timeout") })
		n, err := q.dst.Write(frame.line)
		if !timer.Stop() {
			<-q.failed
			return
		}
		if err != nil || n != len(frame.line) {
			q.fail("output_error")
			return
		}
		if frame.last {
			return
		}
	}
}

func (q *ipcOutput) snapshot() *ipcclient.QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	stats := q.stats
	return &stats
}
