// Package bot 行为机器人核心：连接生命周期、版本无关包分派、移动控制。
// M1 范围：登录+在线保持+移动发包——压测编排的最小可用单元。
package bot

import (
	"os"
	"fmt"
	"sync"
	"sync/atomic"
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
	// onGround 站立标记。默认须为 true（Connect 初始化）：压测 bot 常态
	// 是站立地面；vanilla 语义中悬空（false）使挖掘速度降至 1/5 并影响
	// 移动校验——从不置真曾致生存挖掘被服务端反作弊时间窗持续拒绝。
	onGround bool
	seq      int32
	modProfile   *modproto.SimProfile
	neoforgeNego *modproto.NeoForgeNegotiator
	closed       chan struct{}
	announceOnce chan struct{}
	announceSync sync.Once
	spawnCh      chan struct{}
	// OnDisconnect 断开回调（服务端 kick/网络错误）。
	OnDisconnect func(reason string)
	// OnSpawn 进图回调：首次传送确认（首批世界数据到达）触发一次。
	OnSpawn func()
	// OnPayload 自定义负载观察钩子（调试用）。
	OnPayload func(channel string, data []byte)
	// Entities 实体追踪表（nil 则不追踪——零开销 opt-in）。
	// 用方创建 NewEntityTracker 赋值后，消费循环自动维护。
	Entities *EntityTracker

	payloads   *payloadHub
	payloadsMu sync.RWMutex
	ownEntityID atomic.Int32
	health      float32
	windowID    int
}

// addressSuffix forge 画像加 FML3 身份标记。
func (b *Bot) addressSuffix() string {
	if b.modProfile != nil && b.modProfile.Loader == modproto.LoaderForge {
		return "\x00FML3\x00"
	}
	return ""
}

// Connect 拨号+离线登录+进入 play 态。
func (b *Bot) Connect(addr string) error {
	b.onGround = true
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
		AddressSuffix:      b.addressSuffix(),
	}); err != nil {
		c.Close()
		return fmt.Errorf("登录失败: %w", err)
	}
	// 765+（1.20.2+）configuration 阶段穿越：注册表同步/mod 协商/finish 应答。
	if err := session.TraverseConfiguration(c, reg, b.Protocol, &session.ConfigHooks{
		OnPayload: func(channel string, data []byte, send func(ch string, payload []byte) error) ([]byte, bool) {
			if b.modProfile != nil {
				return b.handleConfigPayload(channel, data, send)
			}
			return nil, false
		},
	}); err != nil {
		c.Close()
		return fmt.Errorf("configuration 阶段失败: %w", err)
	}
	b.conn = session.NewVersionedConn(c, reg, b.Protocol)
	b.conn.OnCustomPayload = func(channel string, data []byte) bool {
		if b.OnPayload != nil {
			b.OnPayload(channel, data)
		}
		if b.dispatchPayload(channel, data) {
			return true
		}
		return b.handleModPayload(channel, data)
	}
	b.spawnCh = make(chan struct{})
	b.conn.OnTeleport = func(x, y, z float64) {
		b.mu.Lock()
		b.x, b.y, b.z = x, y, z
		b.mu.Unlock()
		b.announceSync.Do(func() {
			close(b.spawnCh)
			close(b.announceOnce)
			if b.OnSpawn != nil {
				go b.OnSpawn()
			}
		})
	}
	b.closed = make(chan struct{})
	// play 宣告时序：真机实证 forge 服务端在 play 入口毫秒级窗口内
	// 收到 custom_payload 即 DecoderException 踢出（协议切换竞态，
	// 与字节内容无关——同样字节延迟后完全正常）。真实客户端在收到
	// 首批世界数据后才发 brand——对齐该行为：首次传送回调触发，
	// 2 秒兜底防永不传送的边缘服务端。
	b.announceOnce = make(chan struct{})
	go func() {
		select {
		case <-b.announceOnce:
		case <-time.After(2 * time.Second):
		case <-b.closed:
			return
		}
		_ = b.announcePlay()
	}()
	return nil
}

// Run 读循环：分派 keepalive/传送确认直到断开。
func (b *Bot) Run() error {
	// 位置心跳：vanilla 客户端静止时亦每 20 tick 重发位置——缺了它
	// 服务端侧实体会按重力下坠漂移，挖掘/交互的距离校验随之失败。
	heartbeatStop := make(chan struct{})
	defer close(heartbeatStop)
	go func() {
		// 等首个服务端传送包落地再发，避免 play 前垃圾包流。
		select {
		case <-b.spawnCh:
		case <-heartbeatStop:
			return
		}
		tick := time.NewTicker(1 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-heartbeatStop:
				return
			case <-b.closed:
				return
			case <-tick.C:
				b.mu.Lock()
				x, y, z := b.x, b.y, b.z
				b.mu.Unlock()
				_ = b.SendPosition(x, y, z)
			}
		}
	}()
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
			name, consumed, err := b.conn.HandleFrame(p)
			if os.Getenv("MCBOT_DEBUG") != "" && err == nil && !consumed {
				fmt.Fprintf(os.Stderr, "[pkt] %s\n", name)
			}
			if err != nil {
				if b.OnDisconnect != nil {
					b.OnDisconnect(err.Error())
				}
				close(b.closed)
				return err
			}
			// 实体追踪：未消费的实体系包解码入表。
			// 解析失败静默跳过——追踪是旁路感知，不得反噬主消费循环。
			if !consumed && b.Entities != nil && isEntityPacket(name) {
				body := stripPacketID(p)
				if vals, ok, _ := b.conn.DecodeClientbound(name, body); ok && len(vals) > 0 {
					b.Entities.handlePacket(name, vals)
				} else if os.Getenv("MCBOT_DEBUG") != "" {
					fmt.Fprintf(os.Stderr, "[trk-dbg] %s ok=%v err=%v\n", name, ok, err)
				}
			}
			// 生命征象旁路：join game 捕获自身实体 id、update_health 同步生命值。
			if !consumed && (name == "open_window" || name == "window_close" || name == "close_window") {
				body := stripPacketID(p)
				b.mu.Lock()
				if name == "open_window" {
					if m, ok, _ := b.conn.DecodeClientbound(name, body); ok {
						if id, ok2 := intOf(m["windowId"]); ok2 {
							b.windowID = int(id)
						}
					}
				} else {
					b.windowID = 0
				}
				b.mu.Unlock()
			}
			if !consumed && (name == "login" || name == "update_health") {
				body := stripPacketID(p)
				if m, ok, _ := b.conn.DecodeClientbound(name, body); ok {
					if name == "login" {
						if id, ok2 := intOf(m["entityId"]); ok2 {
							b.ownEntityID.Store(int32(id))
						}
					} else if hp, ok2 := floatOf(m["health"]); ok2 {
						b.mu.Lock()
						b.health = hp
						b.mu.Unlock()
					}
				}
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
		// onGround 为 767 前布尔形态；flags 为 768+ MovementFlags 位掩码
		// （bit0=onGround）。编码器按版本 schema 取其一，多余键忽略。
		"x": x, "y": y, "z": z, "onGround": b.onGround, "flags": b.moveFlags(),
	})
}

// SendPositionLook 发位置+视角包。
func (b *Bot) SendPositionLook(x, y, z float64, yaw, pitch float32) error {
	b.mu.Lock()
	b.x, b.y, b.z = x, y, z
	b.yaw, b.pit = yaw, pitch
	b.mu.Unlock()
	return b.conn.SendPlay("position_look", map[string]any{
		"x": x, "y": y, "z": z, "yaw": yaw, "pitch": pitch, "onGround": b.onGround, "flags": b.moveFlags(),
	})
}

// moveFlags MovementFlags 位掩码：bit0 onGround，bit1 horizontalCollision（不上报）。
func (b *Bot) moveFlags() int64 {
	if b.onGround {
		return 1
	}
	return 0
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

// Spawned 首个服务端传送包到达即关闭——vanilla 时序纪律：
// 服务端权威位置未知前禁止发任何移动包（并发登录下对异步移交的
// 服务端会形成 play 前垃圾包流，触发错态解码踢出）。
func (b *Bot) Spawned() <-chan struct{} { return b.spawnCh }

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

func intOf(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

func floatOf(v any) (float32, bool) {
	switch n := v.(type) {
	case float32:
		return n, true
	case float64:
		return float32(n), true
	case int64:
		return float32(n), true
	}
	return 0, false
}
