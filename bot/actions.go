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

func (b *Bot) handleConfigPayload(channel string, data []byte, send func(ch string, payload []byte) error) ([]byte, bool) {
	if b.modProfile == nil {
		return nil, false
	}
	if b.modProfile.Loader == modproto.LoaderNeoForge {
		if b.neoforgeNego == nil {
			b.neoforgeNego = modproto.NewNeoForgeNegotiator(*b.modProfile)
		}
		responses := b.neoforgeNego.HandlePayload(channel, data)
		// 全部经 send() 按各自通道名发出——返回值通道会错用入向通道名
		//（feature_flags→feature_flags_ack 这类异名应答会被路由错）
		for _, r := range responses {
			_ = send(r.Channel, r.Data)
		}
		// 已消费观察——无应答语义是 false：返回 true 会发出空负载包，
		// 服务器按 typed payload 解码空 brand 必然 IndexOutOfBounds
		//（真机实证：NeoForge 服务器 decoder exception 根因）。
		return nil, false
	}
	return nil, false
}

// startModConfiguration 在 configuration 读循环前主动发起协商链。
// NeoForge 以 minecraft:register 通道表开场；Fabric 无握手，只做通道同步。
func (b *Bot) startModConfiguration(send func(channel string, payload []byte) error) error {
	if b.modProfile == nil {
		return nil
	}
	switch b.modProfile.Loader {
	case modproto.LoaderNeoForge:
		if b.neoforgeNego == nil {
			b.neoforgeNego = modproto.NewNeoForgeNegotiator(*b.modProfile)
		}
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
		b.conn.SendPlay("custom_payload", map[string]any{
			"channel": modproto.ForgeHandshakeChannel,
			"data":    reply,
		})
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
	// 兼容已发布的协议库：旧版 Validate 只检查模组标识。
	switch profile.Loader {
	case "", modproto.LoaderFabric, modproto.LoaderForge, modproto.LoaderNeoForge:
	default:
		return fmt.Errorf("不支持的 mod 加载器 %q（可选 forge/fabric/neoforge）", profile.Loader)
	}
	for _, ch := range profile.Channels {
		if strings.ContainsRune(ch, '\x00') {
			return fmt.Errorf("通道名不能包含注册列表分隔符")
		}
	}
	return profile.Validate()
}

// ModProfile 配置 mod 客户端模拟画像——必须在 Connect 前设置。
func (b *Bot) ModProfile(profile modproto.SimProfile) {
	b.modProfile = &profile
}

// loginPluginHandler 登录插件应答闭包（Connect 内部使用）。
func (b *Bot) loginPluginHandler() func(int32, string, []byte) ([]byte, bool) {
	if b.modProfile == nil {
		return nil
	}
	return modproto.LoginHandler(*b.modProfile)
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
