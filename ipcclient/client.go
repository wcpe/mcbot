// ipcclient 编排器侧 IPC 客户端：驱动 mcbot -ipc 子进程。
// 通用编排对接面——任何外部系统（控制面/测试编排器/压测平台）
// 经本包 spawn+驱动 bot 群，不绑定特定编排系统。
package ipcclient

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

// Client 一个 mcbot IPC 子进程的控制端。
type Client struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	mu        sync.Mutex
	events    chan Event
	closing   chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	waitErr   error
	closeErr  error
}

// Spawn 启动 mcbot 二进制进入 IPC 模式。
func Spawn(binaryPath string) (*Client, error) {
	cmd := exec.Command(binaryPath, "-ipc")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("启动 mcbot 失败: %w", err)
	}
	c := &Client{cmd: cmd, stdin: stdin, events: make(chan Event, 256), closing: make(chan struct{}), done: make(chan struct{})}
	go c.readLoop(stdout)
	return c, nil
}

func (c *Client) readLoop(stdout io.ReadCloser) {
	var readErr error
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 65536), 65536)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil {
			select {
			case c.events <- ev:
				continue
			default:
			}
			// Close 不能等待一个已经停止读取事件的调用者。仅在关闭且队列已满时放弃交付并显式报错。
			select {
			case c.events <- ev:
			case <-c.closing:
				if readErr == nil {
					readErr = errors.New("IPC 关闭时事件队列已满，部分事件未交付")
				}
			}
		}
	}
	if sc.Err() != nil {
		readErr = fmt.Errorf("IPC 事件读取失败: %w", sc.Err())
		_ = stdout.Close()
		_ = c.stdin.Close()
	}
	close(c.events)
	// StdoutPipe 必须读到末尾后再 Wait，否则末行和最后的动作终态可能被截断。
	c.waitErr = c.cmd.Wait()
	if readErr != nil {
		c.waitErr = errors.Join(readErr, c.waitErr)
	}
	close(c.done)
}

// Events 事件流通道。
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
	_, err := c.stdin.Write(append(data, '\n'))
	return err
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
