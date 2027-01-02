// Package bot 行为机器人核心：连接生命周期、版本无关包分派、移动控制。
// M1 范围：登录+在线保持+移动发包——压测编排的最小可用单元。
package bot

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/schema"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// ErrServerKick 表示服务端在游戏阶段明确终止连接，不能作为网络波动自动重试。
var ErrServerKick = errors.New("服务端主动断开")

// ErrLoopPanic 表示单个连接的回调或网络循环发生异常，不包含回调输入。
var ErrLoopPanic = errors.New("机器人循环异常已隔离")

// Bot 单个机器人实例。
type Bot struct {
	Username string
	Protocol int32
	// OnlineMode 为正版服务器提供 session join 与加密验证；nil 表示离线登录。
	OnlineMode session.OnlineModeAuthenticator
	// ViewDistance 是客户端上报的区块视距，零使用原版默认值。
	ViewDistance int
	// MoveHz 控制水平移动同步频率，零按每秒 20 拍。
	MoveHz int
	// SharedReg 共享版本注册表——多 bot 必须共享，
	// 每 bot 各自装载 schema 是纯浪费（200 bot × 177KB JSON 解析实测）。
	SharedReg *version.Registry

	conn *session.VersionedConn
	reg  *schema.Registry
	mu   sync.Mutex
	// 本地主动关闭与位置确认串行。只在两帧入队期间持有，不让 Close 等待世界读取或用户回调。
	confirmMu sync.Mutex
	x, y, z   float64
	yaw, pit  float32
	// onGround 站立标记。默认须为 true（Connect 初始化）：压测 bot 常态
	// 是站立地面；vanilla 语义中悬空（false）使挖掘速度降至 1/5 并影响
	// 移动校验——从不置真曾致生存挖掘被服务端反作弊时间窗持续拒绝。
	onGround     bool
	seq          int32
	handshake    atomic.Uint32
	modProfile   *modproto.SimProfile
	neoforgeNego *modproto.NeoForgeNegotiator
	closed       chan struct{}
	loopFailed   atomic.Bool
	announceOnce chan struct{}
	announceSync sync.Once
	spawnCh      chan struct{}
	// OnDisconnect 断开回调（服务端 kick/网络错误）。
	OnDisconnect func(reason string)
	// OnLogin 在登录成功后、配置协商前同步调用。此时尚不可执行玩家动作，回调应快速返回。
	OnLogin func()
	// OnSpawn 进图回调：首次传送确认（首批世界数据到达）触发一次。
	OnSpawn func()
	// OnSpawnRound 在首次进入世界和每次重生后确认位置时触发，轮次从 1 开始。
	// 普通位置校正不会触发该回调。回调在收包循环内执行，应快速返回。
	OnSpawnRound func(round int64)
	// OnWorldReset 在旧世界失效后同步通知，不代表新世界已就绪。
	OnWorldReset func(reason string)
	// OnPlayResume 在重配置完成或同连接换服后恢复显式声明，失败时结束该连接。
	OnPlayResume     func() error
	resumeOnPosition bool
	reconfigured     bool
	// OnPayload 在分发前同步观察游戏阶段下行负载。回调不能阻塞，跨回调保存数据须复制。
	OnPayload func(channel string, data []byte)
	// OnSystemMessage 旁观已解码的普通系统消息，忽略动作栏。回调不得阻塞收包。
	OnSystemMessage func(text string)
	// OnMessage 按接收顺序旁观实际下行的聊天、系统消息和动作栏。回调不得阻塞收包。
	OnMessage func(ReceivedMessage)
	// WantMessageComponent 按需决定是否提取原始正文组件。默认仅提供可读文本。
	WantMessageComponent func() bool
	messageCursor        uint64
	// OnBlockChange 方块变更旁观钩子：block_change 广播解码后回调。
	// 服务端权威世界状态广播——挖掘/放置验收的正统裁决通道。
	OnBlockChange func(x, y, z int32, state int64)
	// OnPositionCorrection 在服务端校正已确认后同步接收解析相对坐标后的姿态，回调不得阻塞收包。
	OnPositionCorrection func(session.PlayerPose)
	// OnStateChange 在服务端权威状态发生变化后同步通知，回调不得阻塞收包。
	OnStateChange func(State)
	// Entities 实体追踪表（nil 则不追踪——零开销 opt-in）。
	// 用方创建 NewEntityTracker 赋值后，消费循环自动维护。
	Entities *EntityTracker
	// Inventory 背包/窗口状态表（nil 则不跟踪——零开销 opt-in）。
	// 连接前赋值 NewInventoryTracker()，每个连接独占一份。
	Inventory *InventoryTracker
	// World 地面高度表（nil 则关闭重力模拟——零开销 opt-in）。
	// 赋值后启用 vanilla 对齐的重力落地物理：20hz 积分垂直速度，
	// 悬空下落、触面落地，走落边缘时继续模拟下坠。
	World *WorldStore
	// vy 垂直速度（格/tick）。vanilla 积分：vy=(vy-0.08)*0.98，
	// 终端速度 -3.92。传送时清零。
	vx, vy, vz                           float64
	goal                                 movementGoal
	motionReady                          bool
	poseSeq                              uint64
	stateSeq                             uint64
	lastSent                             session.PlayerPose
	lastGround, lastCollision, sprinting bool
	input                                byte
	jumpQueued                           bool
	sincePosition                        int
	healthKnown                          bool
	food                                 int
	foodKnown                            bool
	dimension                            string
	worldSeed                            int64
	worldSeedKnown, respawnPending       bool
	dimensionKnown                       bool
	worldSeq                             uint64
	blockSeq                             uint64
	windowState                          int32
	transactionID                        int16 // 旧版点击序号独立于服务端的背包快照。
	waitingLoad                          bool
	physTickCount                        int
	missingFootingTicks                  uint8
	awaitingSpawnGround                  bool
	wanderClock                          wanderClock
	wanderLandedAt                       time.Time
	waitingForProgress                   atomic.Bool

	payloads       *payloadHub
	payloadsMu     sync.RWMutex
	registrationMu sync.Mutex // 串行处理画像公告和主动注册，避免检查后重复声明。
	declared       []string   // 本轮 play 的只读有序快照，声明变更或重配置后失效。
	ownEntityID    atomic.Int32
	ownEntityKnown bool
	spawnSeq       atomic.Int64
	combatHostile  atomic.Bool
	configuring    atomic.Bool
	// pursuitUntil 追击窗口截止（unix nano）——追击步进写入时刷新。
	// 游走循环据此处裁移动写入权：追击激活期间游走让位并重同步，
	// 两写入源互拽是原地抖动/橡皮筋误判的第一成因。
	pursuitUntil atomic.Int64
	// lastAttack 末次出刀时间（unix nano）——攻速冷却门控，
	// 过快出刀服务端丢弃纯垃圾包。
	lastAttack atomic.Int64
	health     float32
	windowID   int
	// sneaking 潜行意图：768+ 并入 player_input 位（32），771+ 起也是唯一表达方式。
	sneaking bool
	// abilitiesFlags/abilitiesKnown 跟随服务端 abilities 包，SetFlying 在其上改飞行位。
	abilitiesFlags int8
	flyingSpeed    float32
	walkingSpeed   float32
	abilitiesKnown bool
}

// PursuitActive 追击窗口是否激活——移动写入仲裁的让位判据。
func (b *Bot) PursuitActive() bool {
	return time.Now().UnixNano() < b.pursuitUntil.Load()
}

// addressSuffix forge 画像加 FML3 身份标记。
func (b *Bot) addressSuffix() string {
	if b.modProfile != nil && b.modProfile.Loader == modproto.LoaderForge {
		return "\x00FML3\x00"
	}
	return ""
}

// Connect 拨号、登录并进入 play 态。
func (b *Bot) Connect(addr string) error {
	return b.ConnectContext(context.Background(), addr)
}

// ConnectContext 可中断拨号、登录和配置协商。连接交付后由 Run 与 Close 管理生命周期。
func (b *Bot) ConnectContext(ctx context.Context, addr string) error {
	if b.modProfile != nil {
		if !SupportsModProfile(b.Protocol, b.modProfile.Loader) {
			return fmt.Errorf("%w: 加载器画像与协议不符", profile.ErrUnsupported)
		}
		if err := ValidateModProfile(*b.modProfile); err != nil {
			return fmt.Errorf("mod 客户端画像无效: %w", err)
		}
	}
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
	loginIDs, err := session.LoginIDsFromRegistry(reg, b.Protocol)
	if err != nil {
		return fmt.Errorf("协议 %d 登录包表装载失败: %w", b.Protocol, err)
	}
	if b.Entities != nil {
		b.Entities.BindProtocol(b.Protocol)
	}

	host, portNum := splitHostPort(addr)
	nc, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("拨号失败: %w", err)
	}
	c := session.NewConn(nc, 64)
	committed := false
	abort := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer func() {
		abort()
		if !committed {
			_ = c.Close()
		}
	}()
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, err := session.PerformHandshakeAndLogin(c, session.LoginRequest{
		ProtocolVersion:    b.Protocol,
		PacketIDs:          &loginIDs,
		Address:            host,
		Port:               portNum,
		Username:           b.Username,
		LoginPluginHandler: b.loginPluginHandler(),
		AddressSuffix:      b.addressSuffix(),
		OnlineMode:         b.OnlineMode,
	}); err != nil {
		c.Close()
		return fmt.Errorf("登录失败: %w", err)
	}
	if b.OnLogin != nil {
		if err := b.notifyLogin(); err != nil {
			return err
		}
	}
	// 764（1.20.2）起才有配置阶段。763 的加载器画像只需在 play 阶段宣告。
	vc := session.NewVersionedConn(c, reg, b.Protocol)
	if profile.For(b.Protocol).Configuration {
		if err := vc.SendClientInformation(b.ViewDistance); err != nil {
			return err
		}
	}
	if err := b.traverseConfiguration(c); err != nil {
		c.Close()
		return fmt.Errorf("configuration 阶段失败: %w", err)
	}
	if !abort() {
		return ctx.Err()
	}
	_ = c.SetReadDeadline(time.Time{})
	b.conn = vc
	b.declared = nil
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
	b.conn.OnCorrection = b.applyCorrection
	b.closed = make(chan struct{})
	// play 宣告时序：真机实证 forge 服务端在 play 入口毫秒级窗口内
	// 收到 custom_payload 即 DecoderException 踢出（协议切换竞态，
	// 与字节内容无关——同样字节延迟后完全正常）。真实客户端在收到
	// 首批世界数据后才发 brand——对齐该行为：首次传送回调触发，
	// 2 秒兜底防永不传送的边缘服务端。
	b.announceOnce = make(chan struct{})
	committed = true
	if b.modProfile == nil {
		return nil
	}
	go func() {
		defer b.recoverLoop("模组宣告")
		select {
		case <-b.announceOnce:
		case <-time.After(2 * time.Second):
		case <-b.closed:
			return
		}
		// 宣告失败不能让配置了画像的客户端静默退化成普通连接。
		if err := b.announcePlay(); err != nil {
			b.Close()
		}
	}()
	return nil
}

// 连接尚未交给 Run，回调异常必须由 ConnectContext 收回本次拨号资源。
func (b *Bot) notifyLogin() (err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("登录通知异常已隔离")
		}
	}()
	b.OnLogin()
	return nil
}

// Run 读循环：分派 keepalive/传送确认直到断开。
func (b *Bot) Run() (runErr error) {
	motionDone := make(chan struct{})
	defer func() {
		if recover() != nil || b.loopFailed.Load() {
			runErr = ErrLoopPanic
		}
		b.Inventory.disconnect()
		// 断开原因先于 Done 写入：等待 Done 的调用方可直接读到原因。
		if b.OnDisconnect != nil && runErr != nil {
			func() {
				defer b.recoverLoop("断线通知")
				b.OnDisconnect(runErr.Error())
			}()
		}
		close(b.closed)
		b.Close()
		<-motionDone
		if b.loopFailed.Load() {
			runErr = ErrLoopPanic
		}
	}()
	go func() { defer close(motionDone); b.motionLoop() }()
	buf := make([]byte, 64*1024)
	for {
		payloads, err := b.conn.ReadPayload(buf)
		if err != nil {
			return err
		}
		for i, p := range payloads {
			if os.Getenv("MCBOT_FRAMES") != "" {
				fmt.Fprintf(os.Stderr, "[frame] t=%d id=%#x len=%d\n", time.Now().UnixMilli(), p[0], len(p))
			}
			name, consumed, err := b.conn.HandleFrame(p)
			if os.Getenv("MCBOT_DEBUG") != "" && err == nil && !consumed {
				fmt.Fprintf(os.Stderr, "[pkt] %s\n", name)
			}
			if err != nil {
				if name == "kick_disconnect" || name == "disconnect" {
					return fmt.Errorf("%w: %w", ErrServerKick, err)
				}
				return err
			}
			if b.waitingForProgress.Load() && name != "update_time" {
				b.resumeOnWorldActivity(name)
			}
			if consumed {
				continue
			}
			if name == "system_chat" && b.OnSystemMessage != nil {
				b.observeSystemMessage(stripPacketID(p))
			}
			if b.OnMessage != nil {
				switch name {
				case "chat", "player_chat", "profileless_chat", "system_chat", "action_bar":
					b.observeMessage(name, stripPacketID(p))
				}
			}
			if b.Inventory != nil {
				switch name {
				case "open_window", "open_horse_window", "close_window", "held_item_slot", "set_cursor_item", "set_player_inventory":
					b.observeInventory(name, stripPacketID(p))
					continue
				}
			}
			if name == "start_configuration" {
				if len(stripPacketID(p)) != 0 {
					return fmt.Errorf("start_configuration 载荷应为空")
				}
				if err := b.handleStartConfiguration(payloads[i+1:]); err != nil {
					return err
				}
				break
			}
			if name == "login" && !profile.For(b.Protocol).Configuration {
				if err := b.conn.SendClientInformation(b.ViewDistance); err != nil {
					return err
				}
			}
			if name == "multi_block_change" {
				b.multiBlockChange(stripPacketID(p))
			}
			if name == "entity_velocity" {
				b.applyVelocity(stripPacketID(p))
			}
			if name == "player_info" && b.Entities != nil {
				if entries, err := b.conn.ReadPlayers(stripPacketID(p)); err == nil {
					b.Entities.UpdatePlayers(entries)
				}
			}
			// 先在锁外读取高度与碰撞数据，再一次性替换区块。
			if b.World != nil {
				switch name {
				case "map_chunk", "map_chunk_bulk", "unload_chunk":
					b.observeChunk(name, stripPacketID(p))
				}
			}
			if name == "block_change" {
				b.applyBlockChange(stripPacketID(p))
			}
			// 实体追踪：未消费的实体系包解码入表。
			// 解析失败静默跳过——追踪是旁路感知，不得反噬主消费循环。
			if b.Entities != nil && isEntityPacket(name) {
				body := stripPacketID(p)
				// 协议库按版本解析共享的移动布局，避免为两个高频包链接整张静态包表。
				if name == "rel_entity_move" || name == "entity_move_look" {
					if event, known, err := b.conn.DecodeEntityEvent(name, body); known && err == nil {
						b.Entities.ApplyMovement(&event)
					}
				} else if vals, ok, decodeErr := b.conn.DecodeClientbound(name, body); ok && decodeErr == nil && len(vals) > 0 {
					b.Entities.HandlePacket(name, vals)
				} else if os.Getenv("MCBOT_DEBUG") != "" {
					fmt.Fprintf(os.Stderr, "[trk-dbg] %s ok=%v err=%v\n", name, ok, decodeErr)
				}
			}
			// 生命征象旁路：join game 捕获自身实体 id、update_health 同步生命值。
			if name == "open_window" || name == "window_close" || name == "close_window" {
				body := stripPacketID(p)
				b.mu.Lock()
				if name == "open_window" {
					if m, ok, _ := b.conn.DecodeClientbound(name, body); ok {
						if id, ok2 := intOf(m["windowId"]); ok2 {
							b.windowID = int(id)
							b.windowState = 0
						}
					}
				} else {
					b.windowID = 0
					b.windowState = 0
				}
				b.mu.Unlock()
			}
			switch name {
			case "login", "respawn", "update_health", "abilities", "window_items", "set_slot", "explosion", "update_time":
				b.observeState(name, stripPacketID(p))
			}
		}
	}
}

// handleStartConfiguration 在 play 态收到服务器重配请求时，按原版顺序确认并穿越 configuration 阶段。
func (b *Bot) handleStartConfiguration(pending [][]byte) error {
	if !profile.For(b.Protocol).Configuration || b.reg == nil {
		return fmt.Errorf("协议 %d 不支持 play 态重新配置", b.Protocol)
	}
	b.configuring.Store(true)
	defer b.configuring.Store(false)
	b.resetWorld()
	b.worldInvalidated("reconfiguration")
	if b.OnStateChange != nil {
		b.OnStateChange(b.State())
	}
	b.registrationMu.Lock()
	b.declared = nil
	b.registrationMu.Unlock()
	if err := b.conn.SendPlay("configuration_acknowledged", map[string]any{}); err != nil {
		return fmt.Errorf("发送 configuration_acknowledged 失败: %w", err)
	}
	if err := b.conn.SendClientInformation(b.ViewDistance); err != nil {
		return fmt.Errorf("重新配置阶段发送客户端设置失败: %w", err)
	}
	b.conn.PushbackFrames(pending)
	if err := b.traverseConfiguration(b.conn.Conn); err != nil {
		return fmt.Errorf("重新进入 configuration 阶段失败: %w", err)
	}
	return b.resumePlay()
}

func (b *Bot) recoverLoop(scope string) {
	if recover() != nil {
		b.loopFailed.Store(true)
		fmt.Fprintf(os.Stderr, "%s 异常已隔离\n", scope)
		b.Close()
	}
}

// Position 当前坐标（传送同步后由服务端权威更新）。
func (b *Bot) Position() (float64, float64, float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.x, b.y, b.z
}

// Jump 施加 vanilla 跳跃冲量（0.42 竖直初速）。仅在贴地时生效——
// 空中二次跳跃不是原版行为，物理重力积分接管后续弧线。
func (b *Bot) Jump() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.canJumpLocked() {
		return false
	}
	b.vy = 0.42
	b.onGround = false
	b.jumpQueued = true
	return true
}

func (b *Bot) canJumpLocked() bool {
	return b.World != nil && b.onGround && (!b.healthKnown || b.health > 0)
}

// Close 关闭连接。
func (b *Bot) Close() {
	b.Inventory.disconnect()
	if b.conn != nil {
		b.confirmMu.Lock()
		defer b.confirmMu.Unlock()
		b.conn.Close()
	}
}

// Done 断开信号通道。
func (b *Bot) Done() <-chan struct{} { return b.closed }

// Spawned 首个服务端传送包到达即关闭——vanilla 时序纪律：
// 服务端权威位置未知前禁止发任何移动包（并发登录下对异步移交的
// 服务端会形成 play 前垃圾包流，触发错态解码踢出）。
func (b *Bot) Spawned() <-chan struct{} { return b.spawnCh }

// IsSpawned 当前连接是否已经收到首个权威位置。
func (b *Bot) IsSpawned() bool {
	if b.spawnCh == nil {
		return false
	}
	select {
	case <-b.spawnCh:
		return true
	default:
		return false
	}
}

// SpawnEventSeq 返回权威位置确认次数，首次进服与每次重生后各递增一次。
func (b *Bot) SpawnEventSeq() int64 { return b.spawnSeq.Load() }

var _ = time.Second

func splitHostPort(addr string) (string, uint16) {
	host := addr
	port := uint16(25565)
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			host = addr[:i]
			if len(host) > 1 && host[0] == '[' && host[len(host)-1] == ']' {
				host = host[1 : len(host)-1]
			}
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
	case int8:
		return int64(n), true
	case uint8:
		return int64(n), true
	case int16:
		return int64(n), true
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
