package bot

// 行为层：动作原语包装与 mod 客户端模拟接入。

import (
	"fmt"
	"strings"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

// Chat 发送聊天消息。
func (b *Bot) Chat(message string) error {
	if strings.HasPrefix(message, "/") {
		return b.Command(message)
	}
	if message == "" || strings.ContainsAny(message, "\r\n\x00") {
		return fmt.Errorf("聊天内容无效")
	}
	return b.conn.Chat(message)
}

// Command 执行斜杠命令（不带前导斜杠）。
func (b *Bot) Command(cmd string) error {
	cmd = strings.TrimPrefix(cmd, "/")
	if strings.TrimSpace(cmd) == "" || strings.ContainsAny(cmd, "\r\n\x00") {
		return fmt.Errorf("命令内容无效")
	}
	return b.conn.Command(cmd)
}

// Attack 攻击实体。
func (b *Bot) Attack(entityID int32) error {
	if entityID == b.OwnEntityID() {
		return fmt.Errorf("不能攻击自身")
	}
	if b.Entities != nil {
		e, ok := b.Entities.Get(entityID)
		if !ok || !e.Attackable(b.OwnEntityID()) {
			return fmt.Errorf("实体 %d 不可攻击或已离开视野", entityID)
		}
	}
	return b.conn.Attack(entityID, false)
}

// SwingArm 挥臂（攻击动画前置动作）。
func (b *Bot) SwingArm() error {
	return b.conn.SwingArm(0)
}

// DigBlock 完整挖掘序列：start → finish（简化版，未按硬度计时）。
func (b *Bot) DigBlock(x, y, z int32) error {
	if err := b.conn.Dig(session.DigStart, x, y, z, 1, b.nextSeq()); err != nil {
		return err
	}
	return b.conn.Dig(session.DigFinish, x, y, z, 1, b.nextSeq())
}

// PlaceBlock 方块放置。
func (b *Bot) PlaceBlock(x, y, z int32, direction int32) error {
	return b.conn.PlaceBlock(0, x, y, z, direction, 0.5, 1.0, 0.5, false, b.nextSeq())
}

// SetHeldItem 切换快捷栏。
func (b *Bot) SetHeldItem(slot int16) error {
	if slot < 0 || slot > 8 {
		return fmt.Errorf("快捷栏槽位应在 0..8")
	}
	return b.conn.SetHeldItem(slot)
}

// UseItem 使用物品。
func (b *Bot) UseItem() error {
	return b.UseHand(0)
}

// UseHand 以当前视角使用主手或副手物品。
func (b *Bot) UseHand(hand int32) error {
	if hand != 0 && hand != 1 {
		return fmt.Errorf("未知手 %d", hand)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	return b.conn.UseItemFacing(hand, b.seq, b.yaw, b.pit)
}

// 登录和重配置共用应答规则。配置钩子没有错误返回值，必要应答失败后需立即
// 关闭当前连接，阻止同批的配置结束确认，并优先返回原始的协议错误。
func (b *Bot) traverseConfiguration(c *session.Conn) error {
	if b.modProfile == nil {
		return session.TraverseConfiguration(c, b.reg, b.Protocol, nil)
	}
	hooks := &session.ConfigHooks{OnStart: b.startModConfiguration}
	var replyErr error
	if b.modProfile.Loader == modproto.LoaderNeoForge {
		hooks.OnPayload = func(channel string, data []byte, send func(string, []byte) error) ([]byte, bool) {
			// NeoForge 可能在不同频道应答，不能再触发同名自动回复。
			if channel == "neoforge:register" {
				b.handshake.Store(2)
			}
			for _, r := range b.neoforgeNego.HandlePayload(channel, data) {
				if err := send(r.Channel, r.Data); err != nil {
					replyErr = err
					_ = c.Close()
					break
				}
			}
			return nil, false
		}
	}
	err := session.TraverseConfiguration(c, b.reg, b.Protocol, hooks)
	if replyErr != nil {
		return replyErr
	}
	return err
}

// startModConfiguration 在 configuration 读循环前主动发起协商链。
// NeoForge 以 minecraft:register 通道表开场；Fabric 无握手，只做通道同步。
func (b *Bot) startModConfiguration(send func(channel string, payload []byte) error) error {
	if b.modProfile == nil {
		return nil
	}
	switch b.modProfile.Loader {
	case modproto.LoaderNeoForge:
		b.neoforgeNego = modproto.NewNeoForgeNegotiator(*b.modProfile)
		channel, data := b.neoforgeNego.InitialRegistration()
		return send(channel, data)
	case modproto.LoaderFabric:
		channels := modproto.ChannelsForLoader(*b.modProfile)
		if len(channels) == 0 {
			return nil
		}
		return send(modproto.RegisterChannel, modproto.FabricConfigurationSync(channels))
	default:
		return nil
	}
}

// handleModPayload mod 通道入向包分派：forge 握手应答。
// 返回 true 表示已消费。
func (b *Bot) handleModPayload(channel string, data []byte) bool {
	if b.modProfile == nil {
		return false
	}
	if b.modProfile.Loader == modproto.LoaderForge && channel == modproto.ForgeHandshakeChannel {
		reply, ok := modproto.HandleForgePlayPayload(*b.modProfile, data)
		if !ok {
			return false
		}
		if reply == nil {
			return true // 消费但无应答
		}
		// 必要的握手确认无法入队时结束本连接，避免服务端一直等待确认。
		if err := b.SendPayload(modproto.ForgeHandshakeChannel, reply); err != nil {
			b.Close()
		}
		return true
	}
	return false
}

// nextSeq 放置/挖掘序列号（简化：单调递增）。
func (b *Bot) nextSeq() int32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	return b.seq
}

// ValidateModProfile 在 CLI 和库入口统一校验。普通服务端的品牌和通道宣告不依赖配置阶段。
func ValidateModProfile(profile modproto.SimProfile) error {
	return profile.Validate()
}

// ModProfile 配置 mod 客户端模拟画像——必须在 Connect 前设置。
func (b *Bot) ModProfile(profile modproto.SimProfile) {
	profile.Channels = append([]string(nil), profile.Channels...)
	profile.Mods = append([]modproto.ModDefinition(nil), profile.Mods...)
	b.modProfile = &profile
}

// loginPluginHandler 登录插件应答闭包（Connect 内部使用）。
func (b *Bot) loginPluginHandler() func(int32, string, []byte) ([]byte, bool) {
	if b.modProfile == nil {
		return nil
	}
	handler := modproto.LoginHandler(*b.modProfile)
	return func(id int32, ch string, data []byte) ([]byte, bool) {
		if ch == modproto.ForgeLoginWrapper {
			b.handshake.Store(1)
		}
		return handler(id, ch, data)
	}
}

// announcePlay 进 play 后发出 mod 宣告序列。
func (b *Bot) announcePlay() error {
	if b.modProfile == nil {
		return nil
	}
	for _, pair := range modproto.PlayAnnounce(*b.modProfile) {
		if err := b.SendPayload(pair[0], []byte(pair[1])); err != nil {
			return fmt.Errorf("mod 宣告 %s 发送失败: %w", pair[0], err)
		}
	}
	return nil
}

// SupportsModProfile 旧版频道格式不能携带现代加载器的命名空间声明。
func SupportsModProfile(protocol int32, loader modproto.LoaderKind) bool {
	switch loader {
	case "":
		return true
	case modproto.LoaderFabric, modproto.LoaderForge, modproto.LoaderNeoForge:
		return namespacedChannels(protocol)
	}
	return false
}

// ServerHandshake 只报告服务端实际发起的专用询问，品牌和频道公告不会冒充握手成功。
func (b *Bot) ServerHandshake() string {
	switch b.handshake.Load() {
	case 1:
		return "forge"
	case 2:
		return "neoforge"
	}
	return "none"
}
