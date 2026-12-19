package bot

// 行为层：动作原语包装与 mod 客户端模拟接入。

import (
	"fmt"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/session"
)

// Chat 发送聊天消息。
func (b *Bot) Chat(message string) error {
	return b.conn.Chat(message)
}

// Command 执行斜杠命令（不带前导斜杠）。
func (b *Bot) Command(cmd string) error {
	return b.conn.Command(cmd)
}

// Attack 攻击实体。
func (b *Bot) Attack(entityID int32) error {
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
	return b.conn.SetHeldItem(slot)
}

// UseItem 使用物品。
func (b *Bot) UseItem() error {
	return b.conn.UseItem(0, b.nextSeq())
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
		if err := b.conn.SendPlay("custom_payload", map[string]any{
			"channel": pair[0],
			"data":    []byte(pair[1]),
		}); err != nil {
			return fmt.Errorf("mod 宣告 %s 发送失败: %w", pair[0], err)
		}
	}
	return nil
}
