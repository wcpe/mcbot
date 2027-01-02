package bot

import (
	"fmt"

	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/session"
)

// 原版客户端操作面：mcproto 语义原语的 Bot 侧薄封装。
// 全部走 schema 驱动编码；当前协议不存在的包返回明确错误，
// 不静默替换成别的动作。需要未封装的原版包时用 Send 直发。

// Send 直接发送任意 serverbound play 包（name 为 schema 语义名，values 为字段表）。
func (b *Bot) Send(name string, values map[string]any) error {
	if b.conn == nil {
		return fmt.Errorf("机器人未连接")
	}
	return b.conn.SendPlay(name, values)
}

// SendIfSupported 仅当当前协议存在该包时发送，否则返回明确错误。
func (b *Bot) SendIfSupported(name string, values map[string]any) error {
	if b.conn == nil {
		return fmt.Errorf("机器人未连接")
	}
	return b.conn.SendPlayIfSupported(name, values)
}

// ===== 客户端状态 =====

// SetSneaking 潜行开关：≤770 发 entity_action，768+ 同时维护 player_input 位。
func (b *Bot) SetSneaking(on bool) error {
	b.mu.Lock()
	b.sneaking = on
	proto, entityID := b.Protocol, b.OwnEntityID()
	inputs := b.input
	if on {
		inputs |= 32
	} else {
		inputs &^= 32
	}
	sendInput := profile.For(proto).MovementFlags && inputs != b.input
	if sendInput {
		b.input = inputs
	}
	b.mu.Unlock()
	if sneakEntityAction(proto) {
		if err := b.conn.SetSneaking(entityID, on); err != nil {
			return err
		}
	}
	if sendInput {
		return b.conn.PlayerInput(inputs)
	}
	return nil
}

// Sneaking 当前潜行意图。
func (b *Bot) Sneaking() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sneaking
}

// SendOnGround 仅上报落地状态（flying 包，无位置无视角）。
func (b *Bot) SendOnGround(onGround bool) error {
	b.mu.Lock()
	b.onGround = onGround
	b.mu.Unlock()
	return b.conn.SetFlying(onGround)
}

// EntityAction 发送任意实体动作语义名（start_sprinting/stop_sleeping 等）。
func (b *Bot) EntityAction(action string) error {
	return b.conn.EntityAction(b.OwnEntityID(), action)
}

// SendPlayerInput 手动上报移动输入位（768+；运动循环会自动维护常态输入）。
func (b *Bot) SendPlayerInput(inputs uint8) error {
	b.mu.Lock()
	b.input = inputs
	b.mu.Unlock()
	return b.conn.PlayerInput(inputs)
}

// Abilities 最近一次服务端同步的能力位、飞行状态与是否已知。
func (b *Bot) Abilities() (flags int8, flying bool, known bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abilitiesFlags, b.abilitiesFlags&0x02 != 0, b.abilitiesKnown
}

// SendAbilities 上报能力位（0x01 无敌、0x02 飞行、0x04 允许飞行、0x08 创造）。
func (b *Bot) SendAbilities(flags int8) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sendAbilitiesLocked(flags)
}

// 上报与接收端使用同一把锁。入队失败时仍保留最近一次有效的能力状态。
func (b *Bot) sendAbilitiesLocked(flags int8) error {
	if b.conn == nil {
		return session.ErrConnClosed
	}
	if err := b.conn.SendAbilities(flags); err != nil {
		return err
	}
	b.abilitiesFlags = flags
	return nil
}

// SetFlying 切换飞行位并保留服务端同步的其余能力位。
// 运动循环仍按地面物理积分；World 为 nil（关闭重力）时可配合 3D 位置包自由飞行。
func (b *Bot) SetFlying(on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	flags := b.abilitiesFlags
	if on {
		flags |= 0x02
	} else {
		flags &^= 0x02
	}
	return b.sendAbilitiesLocked(flags)
}

// Flying 最近一次能力位中的飞行标记。
func (b *Bot) Flying() bool {
	_, flying, _ := b.Abilities()
	return flying
}

// SendSettings 上报客户端设置。
func (b *Bot) SendSettings(settings session.ClientSettings) error {
	return b.conn.SendClientSettings(settings)
}

// TabComplete 请求命令补全。
func (b *Bot) TabComplete(transactionID int32, text string) error {
	return b.conn.TabComplete(transactionID, text)
}

// ClientCommand 发送 client_command（perform_respawn/request_stats）。
func (b *Bot) ClientCommand(action string) error {
	return b.conn.ClientCommand(action)
}

// RequestStats 请求服务端统计。
func (b *Bot) RequestStats() error {
	return b.conn.RequestStats()
}

// Pong 应答服务端 ping（Run 循环已自动处理，此入口供自定义读循环）。
func (b *Bot) Pong(id int64) error {
	return b.conn.Pong(id)
}

// ConfirmTeleport 确认服务端传送（必须使用服务端下发的 teleportId）。
func (b *Bot) ConfirmTeleport(id int32) error {
	return b.conn.ConfirmTeleport(id)
}

// KeepAlive 应答保活（必须使用服务端下发的 challenge id）。
func (b *Bot) KeepAlive(id int64) error {
	return b.conn.KeepAlive(id)
}

// TickEnd 标记客户端 tick 结束（768+）。
func (b *Bot) TickEnd() error {
	return b.conn.TickEnd()
}

// PlayerLoaded 上报玩家加载完成（769+）。
func (b *Bot) PlayerLoaded() error {
	return b.conn.PlayerLoaded()
}

// ChunkBatchReceived 报告区块批次接收速率（768+）。
func (b *Bot) ChunkBatchReceived(chunksPerTick float32) error {
	return b.conn.ChunkBatchReceived(chunksPerTick)
}

// CookieResponse 回应 play 态 cookie_request（766+）。
func (b *Bot) CookieResponse(key string, value []byte) error {
	return b.conn.CookieResponse(key, value)
}

// MessageAcknowledgement 确认已处理的签名聊天消息数。
func (b *Bot) MessageAcknowledgement(count int32) error {
	return b.conn.MessageAcknowledgement(count)
}

// ChatSessionUpdate 上报聊天签名会话公钥（字段形态随版本）。
func (b *Bot) ChatSessionUpdate(sessionUUID [16]byte, expireTime int64, publicKey, signature any) error {
	return b.conn.ChatSessionUpdate(sessionUUID, expireTime, publicKey, signature)
}

// ===== 交互与物品 =====

// InteractAt 带命中点交互实体。
func (b *Bot) InteractAt(entityID int32, x, y, z float32, hand int32) error {
	return b.conn.InteractAt(entityID, x, y, z, hand, false)
}

// UseItemOnBlock 对方块使用物品/放置方块，可指定命中面与光标偏移。
func (b *Bot) UseItemOnBlock(hand int32, x, y, z int32, face int32, cursorX, cursorY, cursorZ float32, insideBlock bool) error {
	return b.conn.PlaceBlock(hand, x, y, z, face, cursorX, cursorY, cursorZ, insideBlock, b.nextSeq())
}

// DropItem 丢出单个物品。
func (b *Bot) DropItem() error {
	return b.conn.DropItem()
}

// DropStack 丢出整组物品。
func (b *Bot) DropStack() error {
	return b.conn.DropStack()
}

// ReleaseUseItem 结束持续使用（进食/拉弓/举盾松开）。
func (b *Bot) ReleaseUseItem() error {
	return b.conn.ReleaseUseItem()
}

// SwapHands 主副手交换。
func (b *Bot) SwapHands() error {
	return b.conn.SwapHands()
}

// SwingArmOffhand 副手挥臂动画。
func (b *Bot) SwingArmOffhand() error {
	return b.conn.SwingArm(1)
}

// PickItem 选取快捷栏物品（763-768 中键形态）。
func (b *Bot) PickItem(slot int32) error {
	return b.conn.PickItem(slot)
}

// PickItemFromBlock 从方块选取物品（769+）。
func (b *Bot) PickItemFromBlock(x, y, z int32, includeData bool) error {
	return b.conn.PickItemFromBlock(x, y, z, includeData)
}

// PickItemFromEntity 从实体选取物品（769+）。
func (b *Bot) PickItemFromEntity(entityID int32, includeData bool) error {
	return b.conn.PickItemFromEntity(entityID, includeData)
}

// Spectate 旁观指定玩家。
func (b *Bot) Spectate(target [16]byte) error {
	return b.conn.Spectate(target)
}

// ===== 实体动作 =====

// LeaveBed 起床。
func (b *Bot) LeaveBed() error {
	return b.conn.LeaveBed(b.OwnEntityID())
}

// StartRidingJump 骑乘跳跃蓄力开始。
func (b *Bot) StartRidingJump() error {
	return b.conn.StartRidingJump(b.OwnEntityID())
}

// StopRidingJump 骑乘跳跃蓄力结束。
func (b *Bot) StopRidingJump() error {
	return b.conn.StopRidingJump(b.OwnEntityID())
}

// OpenMountInventory 打开坐骑物品栏。
func (b *Bot) OpenMountInventory() error {
	return b.conn.OpenMountInventory(b.OwnEntityID())
}

// StartElytraFly 展开鞘翅滑翔。
func (b *Bot) StartElytraFly() error {
	return b.conn.StartElytraFly(b.OwnEntityID())
}

// ===== 载具 =====

// VehicleMove 上报载具位置与视角。
func (b *Bot) VehicleMove(x, y, z float64, yaw, pitch float32, onGround bool) error {
	return b.conn.VehicleMoveWithGround(x, y, z, yaw, pitch, onGround)
}

// SteerVehicle 载具转向输入（768 起由 player_input 取代）。
func (b *Bot) SteerVehicle(sideways, forward float32, jump, sneak bool) error {
	var flags uint8
	if jump {
		flags |= 1
	}
	if sneak {
		flags |= 2
	}
	return b.conn.SteerVehicle(sideways, forward, flags)
}

// SteerBoat 船桨输入。
func (b *Bot) SteerBoat(leftPaddle, rightPaddle bool) error {
	return b.conn.SteerBoat(leftPaddle, rightPaddle)
}

// ===== 容器与配方 =====

// WindowClick 通用窗口点击（显式 stateId 之外的参数自动取当前窗口状态）。
func (b *Bot) WindowClick(windowID uint8, slot int16, button int8, mode session.ClickMode, changedSlots []session.ChangedSlot, cursorItem map[string]any) error {
	return b.conn.WindowClick(windowID, b.currentWindowState(windowID), slot, button, mode, changedSlots, cursorItem)
}

func (b *Bot) clickSlot(windowID uint8, slot int16, button int8, mode session.ClickMode) error {
	return b.WindowClick(windowID, slot, button, mode, nil, session.EmptySlot())
}

// ClickSlotRight 右键点击槽位（拿半堆/放一件）。
func (b *Bot) ClickSlotRight(windowID uint8, slot int16) error {
	return b.clickSlot(windowID, slot, 1, session.ClickNormal)
}

// ClickSlotNumber 数字键交换到指定快捷栏（0-8）。
func (b *Bot) ClickSlotNumber(windowID uint8, slot int16, hotbar int8) error {
	if hotbar < 0 || hotbar > 8 {
		return fmt.Errorf("快捷栏编号应在 0..8")
	}
	return b.clickSlot(windowID, slot, hotbar, session.ClickHotbar)
}

// ClickSlotDrop 丢出槽位内单个物品。
func (b *Bot) ClickSlotDrop(windowID uint8, slot int16) error {
	return b.clickSlot(windowID, slot, 0, session.ClickThrow)
}

// ClickSlotDropStack 丢出槽位内整组物品。
func (b *Bot) ClickSlotDropStack(windowID uint8, slot int16) error {
	return b.clickSlot(windowID, slot, 1, session.ClickThrow)
}

// ClickSlotPickAll 双击聚拢同类物品。
func (b *Bot) ClickSlotPickAll(windowID uint8, slot int16) error {
	return b.clickSlot(windowID, slot, 0, session.ClickDoubleClick)
}

// ClickSlotMiddle 中键克隆（创造模式）。
func (b *Bot) ClickSlotMiddle(windowID uint8, slot int16) error {
	return b.clickSlot(windowID, slot, 2, session.ClickMiddle)
}

// SetCreativeSlot 创造模式设置槽位物品。
func (b *Bot) SetCreativeSlot(slot int16, item map[string]any) error {
	return b.conn.SetCreativeSlot(slot, item)
}

// RecipeBook 切换配方书开关与筛选。
func (b *Bot) RecipeBook(bookID int32, open, filter bool) error {
	return b.conn.RecipeBook(bookID, open, filter)
}

// DisplayedRecipe 展示指定配方：763-767 string，768+ int64。
func (b *Bot) DisplayedRecipe(recipe any) error {
	return b.conn.DisplayedRecipe(recipe)
}

// SetSlotState 设置槽位状态（765+）。
func (b *Bot) SetSlotState(slotID int32, windowID uint8, state bool) error {
	return b.conn.SetSlotState(slotID, windowID, state)
}

// SelectBundleItem 选择收纳袋物品（768+）。
func (b *Bot) SelectBundleItem(slotID, selectedIndex int32) error {
	return b.conn.SelectBundleItem(slotID, selectedIndex)
}

// ===== 界面与文本 =====

// AdvancementTab 打开/关闭进度标签页。
func (b *Bot) AdvancementTab(action int32, tabID *string) error {
	return b.conn.AdvancementTab(action, tabID)
}

// NameItem 铁砧重命名。
func (b *Bot) NameItem(name string) error {
	return b.conn.NameItem(name)
}

// EditBook 编辑书页/成书标题。
func (b *Bot) EditBook(hand int32, pages []string, title *string) error {
	return b.conn.EditBook(hand, pages, title)
}

// UpdateSign 提交告示牌文本。
func (b *Bot) UpdateSign(x, y, z int32, front bool, lines [4]string) error {
	return b.conn.UpdateSign(x, y, z, front, lines)
}

// SetBeaconEffect 选择信标增益（nil 清除）。
func (b *Bot) SetBeaconEffect(primary, secondary *int32) error {
	return b.conn.SetBeaconEffect(primary, secondary)
}

// ResourcePackReceive 资源包应答（765+ 需要 uuid）。
func (b *Bot) ResourcePackReceive(uuid [16]byte, result int32) error {
	return b.conn.ResourcePackReceive(uuid, result)
}

// ===== 管理与创造工具 =====

// GenerateStructure 触发结构方块生成。
func (b *Bot) GenerateStructure(x, y, z int32, levels int32, keepJigsaws bool) error {
	return b.conn.GenerateStructure(x, y, z, levels, keepJigsaws)
}

// QueryBlockNBT 查询方块 NBT。
func (b *Bot) QueryBlockNBT(transactionID int32, x, y, z int32) error {
	return b.conn.QueryBlockNBT(transactionID, x, y, z)
}

// QueryEntityNBT 查询实体 NBT。
func (b *Bot) QueryEntityNBT(transactionID, entityID int32) error {
	return b.conn.QueryEntityNBT(transactionID, entityID)
}

// SetDifficulty 设置难度。
func (b *Bot) SetDifficulty(difficulty string) error {
	return b.conn.SetDifficulty(difficulty)
}

// LockDifficulty 锁定/解锁难度。
func (b *Bot) LockDifficulty(locked bool) error {
	return b.conn.LockDifficulty(locked)
}

// UpdateCommandBlock 提交命令方块编辑。
func (b *Bot) UpdateCommandBlock(x, y, z int32, command string, mode int32, flags uint8) error {
	return b.conn.UpdateCommandBlock(x, y, z, command, mode, flags)
}

// UpdateCommandBlockMinecart 提交命令方块矿车编辑。
func (b *Bot) UpdateCommandBlockMinecart(entityID int32, command string, trackOutput bool) error {
	return b.conn.UpdateCommandBlockMinecart(entityID, command, trackOutput)
}

// UpdateJigsawBlock 提交拼图方块编辑。
func (b *Bot) UpdateJigsawBlock(x, y, z int32, name, target, pool, finalState, jointType string, selectionPriority, placementPriority int32) error {
	return b.conn.UpdateJigsawBlock(x, y, z, name, target, pool, finalState, jointType, selectionPriority, placementPriority)
}

// UpdateStructureBlock 提交结构方块编辑。
func (b *Bot) UpdateStructureBlock(update session.StructureBlockUpdate) error {
	return b.conn.UpdateStructureBlock(update)
}

// ChangeGameMode 切换自身游戏模式（771+）。
func (b *Bot) ChangeGameMode(mode string) error {
	return b.conn.ChangeGameMode(mode)
}

// SetTestBlock 设置测试方块（770+，开发工具）。
func (b *Bot) SetTestBlock(x, y, z int32, mode int32, message string) error {
	return b.conn.SetTestBlock(x, y, z, mode, message)
}

// DebugSubscription 订阅调试数据（773+）。
func (b *Bot) DebugSubscription(subscriptions []int32) error {
	return b.conn.DebugSubscription(subscriptions)
}

// CustomClickAction 发送对话框自定义点击动作（771+）。
func (b *Bot) CustomClickAction(id string, nbt any) error {
	return b.conn.CustomClickAction(id, nbt)
}
