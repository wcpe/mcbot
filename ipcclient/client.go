// ipcclient 编排器侧 IPC 客户端：驱动 mcbot -ipc 子进程。
// 通用编排对接面——任何外部系统（控制面/测试编排器/压测平台）
// 经本包 spawn+驱动 bot 群，不绑定特定编排系统。
package ipcclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
	"unicode/utf8"
)

// Client 一个 mcbot IPC 子进程的控制端。
type Client struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	mu         sync.Mutex
	events     chan Event
	closing    chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
	waitErr    error
	closeErr   error
	diagnostic ipcDiagnostic
}

// Spawn 启动 mcbot 二进制进入 IPC 模式。
func Spawn(binaryPath string) (*Client, error) {
	return startClient(exec.Command(binaryPath, "-ipc"))
}

func startClient(cmd *exec.Cmd) (*Client, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	c := &Client{cmd: cmd, stdin: stdin, events: make(chan Event, MaxBufferedEvents), closing: make(chan struct{}), done: make(chan struct{})}
	cmd.Stderr = &c.diagnostic
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("启动 mcbot 失败: %w", err)
	}
	go c.readLoop(stdout)
	return c, nil
}

func (c *Client) readLoop(stdout io.ReadCloser) {
	var readErr error
	var budget eventBudget
	sc := NewEventScanner(stdout)
	for sc.Scan() {
		if readErr != nil {
			// 已经明确报告失败，继续排空管道，给子进程机会正常处理 quit 和回收连接。
			continue
		}
		var ev Event
		line := sc.Bytes()
		if !utf8.Valid(line) || json.Unmarshal(line, &ev) != nil || ev.Event == "" {
			readErr = ErrInvalidEvent
		} else {
			readErr = budget.deliver(c, ev, len(line))
		}
		if readErr != nil {
			// Close 等待 readLoop 完成，不能在本协程中同步调用。
			go c.Close()
		}
	}
	if sc.Err() != nil {
		if readErr == nil {
			readErr = fmt.Errorf("IPC 事件读取失败: %w", sc.Err())
			go c.Close()
		}
		_ = stdout.Close()
	}
	close(c.events)
	// StdoutPipe 必须读到末尾后再 Wait，否则末行和最后的动作终态可能被截断。
	c.waitErr = c.cmd.Wait()
	if c.waitErr != nil && c.diagnostic.code != "" {
		c.waitErr = fmt.Errorf("IPC %s: %w", c.diagnostic.code, c.waitErr)
	}
	if readErr != nil {
		c.waitErr = errors.Join(readErr, c.waitErr)
	}
	close(c.done)
}

// Events 返回有界事件流。消费端应持续读取，通道关闭后用 Close 核对交付结果。
func (c *Client) Events() <-chan Event { return c.events }

// Send 发命令（任意 json 结构——契约见 mcbot ipc.go）。
func (c *Client) Send(cmd map[string]any) error {
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return c.sendLine(data)
}

func (c *Client) sendLine(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.closing:
		return io.ErrClosedPipe
	case <-c.done:
		return io.ErrClosedPipe
	default:
	}
	if len(data) > MaxCommandBytes {
		return ErrFrameTooLarge
	}
	n, err := c.stdin.Write(append(data, '\n'))
	if err == nil && n != len(data)+1 {
		return io.ErrShortWrite
	}
	return err
}

// 只保留进程自己的固定分类，避免向 SDK 调用者回显 stderr 中的环境和私有内容。
type ipcDiagnostic struct {
	prefix [32]byte
	n      int
	code   string
}

func (d *ipcDiagnostic) Write(data []byte) (int, error) {
	size := len(data)
	for len(data) > 0 {
		line, rest, complete := bytes.Cut(data, []byte{'\n'})
		d.n += copy(d.prefix[d.n:], line)
		if !complete {
			break
		}
		word, _, _ := bytes.Cut(d.prefix[:d.n], []byte{' '})
		switch string(word) {
		case "input_error", "output_error", "output_timeout", "output_overflow", "output_frame_too_large", "shutdown_timeout":
			d.code = string(word)
		}
		d.n = 0
		data = rest
	}
	return size, nil
}

// SpawnBot 便捷：spawn 一个 bot。
func (c *Client) SpawnBot(id, addr, username string, protocol int32) error {
	return c.SendCommand(Command{
		Cmd: "spawn", ID: id, Addr: addr,
		Username: username, Protocol: protocol,
	})
}

// Negotiate 选择普通 IPC 的协议版本。旧客户端可以继续直接发送旧命令。
func (c *Client) Negotiate(requestID string, versions ...int) error {
	return c.SendCommand(Command{Cmd: "negotiate", RequestID: requestID, IPCVersions: versions})
}

// Close 请求子进程退出并回收管道。并发或重复调用返回同一结果。超过五秒时强制终止并报错。
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		close(c.closing)
		// 写管道本身可能因子进程不再读取而阻塞，超时预算包含等待写锁和发送 quit。
		go func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			_, _ = io.WriteString(c.stdin, "{\"cmd\":\"quit\"}\n")
			_ = c.stdin.Close()
		}()
		select {
		case <-c.done:
			c.closeErr = c.waitErr
		case <-time.After(5 * time.Second):
			_ = c.cmd.Process.Kill()
			<-c.done
			c.closeErr = errors.Join(errors.New("IPC 关闭超时，已强制终止子进程"), c.waitErr)
		}
	})
	return c.closeErr
}
