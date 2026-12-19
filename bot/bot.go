// Package bot 行为机器人核心：连接生命周期、版本无关包分派、移动控制。
// M1 范围：登录+在线保持+移动发包——压测编排的最小可用单元。
package bot

import (
	"fmt"
	"sync"
	"time"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/schema"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// Bot 单个机器人实例。
type Bot struct {
	Username string
	Protocol int32
	// SharedReg 共享版本注册表——多 bot 必须共享，
	// 每 bot 各自装载 schema 是纯浪费（200 bot × 177KB JSON 解析实测）。
	SharedReg *version.Registry

	conn     *session.VersionedConn
	reg      *schema.Registry
	mu       sync.Mutex
	x, y, z  float64
	yaw, pit float32
	onGround bool
	seq      int32
	modProfile *modproto.SimProfile
	closed   chan struct{}
	// OnDisconnect 断开回调（服务端 kick/网络错误）。
	OnDisconnect func(reason string)
}

// Connect 拨号+离线登录+进入 play 态。
func (b *Bot) Connect(addr string) error {
	vreg := b.SharedReg
	if vreg == nil {
		vreg = version.NewRegistry()
	}
	reg, err := vreg.Load(b.Protocol)
	if err != nil {
		return fmt.Errorf("协议 %d schema 装载失败: %w", b.Protocol, err)
	}
	b.reg = reg

	host, portNum := splitHostPort(addr)
	c, err := session.Dial(addr, 10*time.Second, 64)
	if err != nil {
		return fmt.Errorf("拨号失败: %w", err)
	}
	if _, err := session.PerformHandshakeAndLogin(c, session.LoginRequest{
		ProtocolVersion:    b.Protocol,
		Address:            host,
		Port:               portNum,
		Username:           b.Username,
		LoginPluginHandler: b.loginPluginHandler(),
	}); err != nil {
		c.Close()
		return fmt.Errorf("登录失败: %w", err)
	}
	b.conn = session.NewVersionedConn(c, reg, b.Protocol)
	b.conn.OnTeleport = func(x, y, z float64) {
		b.mu.Lock()
		b.x, b.y, b.z = x, y, z
		b.mu.Unlock()
	}
	b.closed = make(chan struct{})
	if err := b.announcePlay(); err != nil {
		return err
	}
	return nil
}

// Run 读循环：分派 keepalive/传送确认直到断开。
func (b *Bot) Run() error {
	buf := make([]byte, 256*1024)
	for {
		payloads, err := b.conn.ReadPayload(buf)
		if err != nil {
			if b.OnDisconnect != nil {
				b.OnDisconnect(err.Error())
			}
			close(b.closed)
			return err
		}
		for _, p := range payloads {
			if _, _, err := b.conn.HandleFrame(p); err != nil {
				if b.OnDisconnect != nil {
					b.OnDisconnect(err.Error())
				}
				close(b.closed)
				return err
			}
		}
	}
}

// SendPosition 发位置包（语义名版本无关）。
func (b *Bot) SendPosition(x, y, z float64) error {
	b.mu.Lock()
	b.x, b.y, b.z = x, y, z
	b.mu.Unlock()
	return b.conn.SendPlay("position", map[string]any{
		"x": x, "y": y, "z": z, "onGround": b.onGround,
	})
}

// SendPositionLook 发位置+视角包。
func (b *Bot) SendPositionLook(x, y, z float64, yaw, pitch float32) error {
	b.mu.Lock()
	b.x, b.y, b.z = x, y, z
	b.yaw, b.pit = yaw, pitch
	b.mu.Unlock()
	return b.conn.SendPlay("position_look", map[string]any{
		"x": x, "y": y, "z": z, "yaw": yaw, "pitch": pitch, "onGround": b.onGround,
	})
}

// Position 当前坐标（传送同步后由服务端权威更新）。
func (b *Bot) Position() (float64, float64, float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.x, b.y, b.z
}

// Close 关闭连接。
func (b *Bot) Close() {
	if b.conn != nil {
		b.conn.Close()
	}
}

// Done 断开信号通道。
func (b *Bot) Done() <-chan struct{} { return b.closed }

var _ = time.Second

func splitHostPort(addr string) (string, uint16) {
	host := addr
	port := uint16(25565)
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			host = addr[:i]
			var p int
			for _, c := range addr[i+1:] {
				if c < '0' || c > '9' {
					return addr, port
				}
				p = p*10 + int(c-'0')
			}
			if p > 0 && p < 65536 {
				port = uint16(p)
			}
			break
		}
	}
	return host, port
}
