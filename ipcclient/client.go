// ipcclient 编排器侧 IPC 客户端：驱动 mcbot -ipc 子进程。
// 通用编排对接面——任何外部系统（控制面/测试编排器/压测平台）
// 经本包 spawn+驱动 bot 群，不绑定特定编排系统。
package ipcclient

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// Client 一个 mcbot IPC 子进程的控制端。
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	mu     sync.Mutex
	events chan Event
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
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 mcbot 失败: %w", err)
	}
	c := &Client{cmd: cmd, stdin: stdin, events: make(chan Event, 256)}
	go c.readLoop(stdout)
	return c, nil
}

func (c *Client) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 65536), 65536)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil {
			c.events <- ev
		}
	}
	close(c.events)
}

// Events 事件流通道。
func (c *Client) Events() <-chan Event { return c.events }

// Send 发命令（任意 json 结构——契约见 mcbot ipc.go）。
func (c *Client) Send(cmd map[string]any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return c.sendLineLocked(data)
}

func (c *Client) sendLine(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendLineLocked(data)
}

func (c *Client) sendLineLocked(data []byte) error {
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

// Close 终止子进程。
func (c *Client) Close() error {
	_ = c.Send(map[string]any{"cmd": "quit"})
	return c.cmd.Wait()
}
