package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// 正常输入结束时给排在前面的同步命令一个短暂的完成窗口。
// 清理总时限要小于容器约定的 5 秒，管道无人读取时也不能无限等待。
const (
	inputDrainGrace    = time.Second
	processStopTimeout = 3 * time.Second
)

type processExit struct {
	reason    string
	requestID string
	code      int
	oversized bool
}

func (e *processExit) Error() string { return e.reason }

// 由第一次停止请求决定收尾原因。若最后一行也写不出去，不能把正常退出报告给父进程。
type processControl struct {
	ctx          context.Context
	stop         context.CancelCauseFunc
	outMu        sync.Mutex
	outputFailed atomic.Bool
	ipc          *ipcOutput
}

func (p *processControl) exit() *processExit {
	end, _ := context.Cause(p.ctx).(*processExit)
	return end
}

func (p *processControl) writeJSONLocked(v any) {
	if p.outputFailed.Load() {
		return
	}
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		p.failOutput()
	}
}

func (p *processControl) failOutput() {
	p.outputFailed.Store(true)
	p.stop(&processExit{reason: "output_error", code: 1})
}

func runCLI(args []string) int {
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	p := &processControl{ctx: ctx, stop: stop}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	done := make(chan int, 1)
	go func() { done <- p.run(args) }()
	var status int
	select {
	case status = <-done:
		return p.status(status)
	case sig := <-signals:
		if sig == os.Interrupt {
			stop(&processExit{reason: "sigint", code: 130})
		} else {
			stop(&processExit{reason: "sigterm", code: 143})
		}
	case <-ctx.Done():
	}
	select {
	case status = <-done:
		return p.status(status)
	case <-time.After(processStopTimeout):
		fmt.Fprintln(os.Stderr, "shutdown_timeout 进程清理超时")
		if e := p.exit(); e.code > 1 {
			return e.code
		}
		return 1
	}
}

func (p *processControl) status(status int) int {
	if p.outputFailed.Load() {
		reason := "output_error"
		if p.ipc != nil {
			if e := p.ipc.failure.Load(); e != nil {
				reason = e.reason
			}
		}
		fmt.Fprintln(os.Stderr, reason, "无法完整交付控制管道输出")
		return 1
	}
	if end := p.exit(); end != nil {
		if end.oversized {
			fmt.Fprintln(os.Stderr, "input_error frame_too_large 命令超过字节上限")
		} else if end.reason == "input_error" {
			fmt.Fprintln(os.Stderr, "input_error 无法读取控制管道或输入行过长")
		}
		return end.code
	}
	return status
}

func validServerAddress(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	return err == nil && parseErr == nil && n != 0 && host != "" && !strings.ContainsAny(host, " \t\r\n\x00")
}

// 不回显网络错误原文。拨号失败可能包含地址，登录失败可能包含服务端发来的私有文本。
func connectionFailure(err error) (code, message string, retryable bool) {
	var op *net.OpError
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "CONNECT_CANCELLED", "连接已取消", false
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout():
		return "CONNECT_TIMEOUT", "连接或登录超时", true
	case errors.As(err, &op) && op.Op == "dial":
		return "CONNECT_FAILED", "无法连接服务器", true
	default:
		return "CONNECT_FAILED", "登录或配置协商失败", false
	}
}
