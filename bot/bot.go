// Package bot 行为机器人核心：连接生命周期、版本无关包分派、移动控制。
// M1 范围：登录+在线保持+移动发包——压测编排的最小可用单元。
package bot

import (
	"encoding/binary"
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
	// OnBlockChange 方块变更旁观钩子：block_change 广播解码后回调。
	// 服务端权威世界状态广播——挖掘/放置验收的正统裁决通道。
	OnBlockChange func(x, y, z int32, state int64)
	// Entities 实体追踪表（nil 则不追踪——零开销 opt-in）。
	// 用方创建 NewEntityTracker 赋值后，消费循环自动维护。
	Entities *EntityTracker
	// World 地面高度表（nil 则关闭重力模拟——零开销 opt-in）。
	// 赋值后启用 vanilla 对齐的重力落地物理：20hz 积分垂直速度，
	// 悬空下落、触面落地、走落边缘自然下坠——服务端 flying 反作弊免疫。
	World *WorldStore
	// vy 垂直速度（格/tick）。vanilla 积分：vy=(vy-0.08)*0.98，
	// 终端速度 -3.92。传送时清零。
	vy float64
	physTickCount int

	payloads   *payloadHub
	payloadsMu sync.RWMutex
	ownEntityID  atomic.Int32
	combatHostile atomic.Bool
	// pursuitUntil 追击窗口截止（unix nano）——追击步进写入时刷新。
	// 游走循环据此处裁移动写入权：追击激活期间游走让位并重同步，
	// 两写入源互拽是原地抖动/橡皮筋误判的第一成因。
	pursuitUntil atomic.Int64
	// lastAttack 末次出刀时间（unix nano）——攻速冷却门控，
	// 过快出刀服务端丢弃纯垃圾包。
	lastAttack atomic.Int64
	health      float32
	windowID    int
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
		if os.Getenv("MCBOT_DEBUG") != "" {
			fmt.Printf("[tp] %s teleport x=%.1f y=%.1f z=%.1f\n", b.Username, x, y, z)
		}
		b.mu.Lock()
		b.x, b.y, b.z = x, y, z
		b.vy = 0
		b.mu.Unlock()
		if b.World != nil {
			b.World.EvictBeyond(int32(floorF(x))>>4, int32(floorF(z))>>4)
		}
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
	// 重力物理：20hz 垂直积分。悬空（脚下无支撑）下落，触 heightmap
	// 站立面落地。vanilla 对齐——服务端 flying 反作弊按「悬空且 y 不下降」
	// 累计踢出，重力下落即免疫。无地面数据时保持不动（fail-open 不坠虚空）。
	if b.World != nil {
		physStop := make(chan struct{})
		defer close(physStop)
		go func() {
			select {
			case <-b.spawnCh:
			case <-physStop:
				return
			}
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-physStop:
					return
				case <-b.closed:
					return
				case <-tick.C:
					b.physicsStep()
				}
			}
		}()
	}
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
			if os.Getenv("MCBOT_FRAMES") != "" {
				fmt.Fprintf(os.Stderr, "[frame] t=%d id=%#x len=%d\n", time.Now().UnixMilli(), p[0], len(p))
			}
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
			// 高度表采集：map_chunk/unload_chunk 旁路解码。只读前缀
			// （x,z,heightmaps），chunk 体数据不触碰——成本可忽略。
			if !consumed && b.World != nil && (name == "map_chunk" || name == "unload_chunk") {
				body := stripPacketID(p)
				if name == "map_chunk" {
					if cx, cz, hm, err := ParseChunkHeightmap(body, b.Protocol); err == nil {
						b.World.SetChunk(cx, cz, hm)
					}
				} else if len(body) >= 8 {
					b.World.ForgetChunk(int32(binary.BigEndian.Uint32(body[0:4])), int32(binary.BigEndian.Uint32(body[4:8])))
				}
			}
			// 方块变更旁观：position 打包 long（x 26/z 26/y 12 符号扩展）
			// + blockstate varint。手工解析——schema 全解码对热路径过重。
			if !consumed && name == "block_change" && b.OnBlockChange != nil {
				body := stripPacketID(p)
				if len(body) >= 9 {
					packed := int64(binary.BigEndian.Uint64(body[0:8]))
					px := int32(packed >> 38)
					py := int32(packed << 52 >> 52)
					pz := int32(packed << 26 >> 38)
					state, sn := readVarintBytes(body[8:])
					if sn > 0 {
						b.OnBlockChange(px, py, pz, int64(state))
					}
				}
			}
			// 实体追踪：未消费的实体系包解码入表。
			// 解析失败静默跳过——追踪是旁路感知，不得反噬主消费循环。
			if b.Entities != nil && name == "respawn" {
				b.Entities.Reset()
			}
			if !consumed && b.Entities != nil && isEntityPacket(name) {
				body := stripPacketID(p)
				// 类型化快道优先：命中即零分配静态解码消费；
				// 未命中（非直译包/形态漂移）回退解释器。
				handled := false
				if typed, ok := b.conn.DecodeTypedClientbound(name, body); ok {
					handled = b.Entities.handleTyped(name, typed)
				}
				if !handled {
					if vals, ok, _ := b.conn.DecodeClientbound(name, body); ok && len(vals) > 0 {
						b.Entities.handlePacket(name, vals)
					} else if os.Getenv("MCBOT_DEBUG") != "" {
						fmt.Fprintf(os.Stderr, "[trk-dbg] %s ok=%v err=%v\n", name, ok, err)
					}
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

// physicsTick vanilla 垂直物理一拍：支撑判定 → 落地/贴地步进或重力积分。
// 规则：
//   - 脚下有 heightmap 数据且 y 在站立面 ±步进窗内：贴地（踏上矮台阶自动步进，
//     1.2 格窗对齐 vanilla 自动步进 0.6 加余量），vy 清零，onGround=true
//   - 否则悬空：vy=(vy-0.08)*0.98（终端 -3.92）积分下落，触及站立面即落地
//   - 无 heightmap 数据：保持不动（fail-open——宁悬浮不坠虚空，chunk 随后即达）
func (b *Bot) physicsTick() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.physicsTickLocked()
}

// physicsTickLocked 锁内物理一拍，返回位置是否变化。
func (b *Bot) physicsTickLocked() bool {
	ground, ok := b.World.GroundY(b.x, b.z)
	if ok && b.y >= ground-0.02 && b.y <= ground+0.65 {
		// 贴地支撑带：站住或步进上升（0.65 对齐 vanilla 自动步进 0.6——
		// 更宽的窗口会把整格高差瞬吸上去，单拍位移超速触发反作弊）
		if b.vy <= 0 {
			landed := !b.onGround || b.y != ground
			b.y = ground
			b.vy = 0
			b.onGround = true
			return landed
		}
	}
	if !ok {
		// 高度表未覆盖（新入区块数据未达/超视距）：fail-open 报站立。
		// 否则位置冻结+onGround=false 会被服务端悬空判据累计踢出
		// ——与 CollideHorizontal 的缺数据放行纪律同源。
		if !b.onGround {
			b.onGround = true
			return true
		}
		return false
	}
	// 悬空重力积分
	b.vy = (b.vy - 0.08) * 0.98
	if b.vy < -3.92 {
		b.vy = -3.92
	}
	b.y += b.vy
	b.onGround = false
	if b.y <= ground {
		b.y = ground
		b.vy = 0
		b.onGround = true
	}
	return true
}

// physicsStep 物理一拍+按需发包。vanilla 纪律：位置变化即发包——
// 自由落体时每拍移动必达 20hz 发送，服务端看到的单步位移与真实
// 客户端同构（终端速度 3.92/拍），不会触发 moved too quickly。
// 若发包频率依赖行为层（游走/心跳），驻留或低频心跳期下落会攒出
// 几十格单步位移被反作弊回弹循环——实测事故形态。
func (b *Bot) physicsStep() {
	b.mu.Lock()
	moved := b.physicsTickLocked()
	x, y, z := b.x, b.y, b.z
	b.physTickCount++
	evict := b.physTickCount%100 == 0
	b.mu.Unlock()
	// 游走迁移的窗口驱逐：传送回调只覆盖瞬移场景，步行跨 chunk 的
	// 积累靠这里——5 秒一拍，超窗 chunk 释放防无界增长。
	if evict && b.World != nil {
		b.World.EvictBeyond(int32(floorF(x))>>4, int32(floorF(z))>>4)
	}
	if moved {
		if os.Getenv("MCBOT_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "[phys] y=%.2f vy=%.2f og=%v\n", y, b.vy, b.onGround)
		}
		_ = b.SendPosition(x, y, z)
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
	if !b.onGround {
		return false
	}
	b.vy = 0.42
	b.onGround = false
	return true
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
