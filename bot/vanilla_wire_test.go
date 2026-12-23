package bot

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// newWireBot 建立 net.Pipe 连接：Bot 侧真实编码，测试侧读取原始帧。
func newWireBot(t *testing.T, proto int32) (*Bot, <-chan []byte, func()) {
	t.Helper()
	clientNet, serverNet := net.Pipe()
	conn := session.NewConn(clientNet, 16)
	reg := version.NewRegistry()
	loaded, err := reg.Load(proto)
	if err != nil {
		t.Fatalf("装载协议 %d 失败: %v", proto, err)
	}
	b := &Bot{
		Username:  "wire",
		Protocol:  proto,
		SharedReg: reg,
		conn:      session.NewVersionedConn(conn, loaded, proto),
		windowID:  1,
	}
	frames := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 8192)
		pending := make([]byte, 0, 8192)
		for {
			n, err := serverNet.Read(buf)
			if err != nil {
				return
			}
			pending = append(pending, buf[:n]...)
			// 写循环可能把多帧合并成一次 Write：按 length 前缀切回单帧。
			for {
				length, m := binary.Uvarint(pending)
				if m <= 0 || len(pending) < m+int(length) {
					break
				}
				frames <- append([]byte(nil), pending[:m+int(length)]...)
				pending = pending[m+int(length):]
			}
		}
	}()
	return b, frames, func() {
		_ = conn.Close()
		_ = serverNet.Close()
	}
}

// packetIDOf 解析帧：length varint + body，body 首字段为包 id varint。
func packetIDOf(t *testing.T, frame []byte) int32 {
	t.Helper()
	_, n := binary.Uvarint(frame)
	if n <= 0 || n >= len(frame) {
		t.Fatalf("帧长度前缀无效: %x", frame)
	}
	id, m := binary.Uvarint(frame[n:])
	if m <= 0 {
		t.Fatalf("包 id 无效: %x", frame)
	}
	return int32(id)
}

// TestVanillaWrappersWire 每个原版操作封装至少锁定一次真实上行包 id。
func TestVanillaWrappersWire(t *testing.T) {
	type wireCase struct {
		label  string
		proto  int32
		packet string
		frames int
		run    func(*Bot) error
	}
	tab := "minecraft:story/root"
	uuid := [16]byte{1, 2, 3}
	primary := int32(1)
	cases := []wireCase{
		{label: "send_generic", packet: "tab_complete", run: func(b *Bot) error {
			return b.Send("tab_complete", map[string]any{"transactionId": int64(1), "text": "/x"})
		}},
		{label: "drop_item", packet: "block_dig", run: func(b *Bot) error { return b.DropItem() }},
		{label: "drop_stack", packet: "block_dig", run: func(b *Bot) error { return b.DropStack() }},
		{label: "release_use", packet: "block_dig", run: func(b *Bot) error { return b.ReleaseUseItem() }},
		{label: "swap_hands", packet: "block_dig", run: func(b *Bot) error { return b.SwapHands() }},
		{label: "swing_offhand", packet: "arm_animation", run: func(b *Bot) error { return b.SwingArmOffhand() }},
		{label: "interact_at", packet: "use_entity", run: func(b *Bot) error { return b.InteractAt(7, 0.5, 1, 0.5, 0) }},
		{label: "use_item_on", packet: "block_place", run: func(b *Bot) error {
			return b.UseItemOnBlock(0, 1, 2, 3, 1, 0.5, 0.5, 0.5, false)
		}},
		{label: "pick_item", packet: "pick_item", run: func(b *Bot) error { return b.PickItem(3) }},
		{label: "pick_block", proto: 769, packet: "pick_item_from_block", run: func(b *Bot) error {
			return b.PickItemFromBlock(1, 2, 3, true)
		}},
		{label: "pick_entity", proto: 769, packet: "pick_item_from_entity", run: func(b *Bot) error {
			return b.PickItemFromEntity(9, false)
		}},
		{label: "spectate", packet: "spectate", run: func(b *Bot) error { return b.Spectate(uuid) }},
		{label: "leave_bed", packet: "entity_action", run: func(b *Bot) error { return b.LeaveBed() }},
		{label: "entity_action", packet: "entity_action", run: func(b *Bot) error { return b.EntityAction("start_sprinting") }},
		{label: "send_on_ground", packet: "flying", run: func(b *Bot) error { return b.SendOnGround(true) }},
		{label: "player_input", proto: 768, packet: "player_input", run: func(b *Bot) error { return b.SendPlayerInput(1) }},
		{label: "riding_jump", packet: "entity_action", run: func(b *Bot) error { return b.StartRidingJump() }},
		{label: "stop_riding_jump", packet: "entity_action", run: func(b *Bot) error { return b.StopRidingJump() }},
		{label: "open_mount", packet: "entity_action", run: func(b *Bot) error { return b.OpenMountInventory() }},
		{label: "elytra", packet: "entity_action", run: func(b *Bot) error { return b.StartElytraFly() }},
		{label: "vehicle_move", packet: "vehicle_move", run: func(b *Bot) error {
			return b.VehicleMove(1, 2, 3, 45, 10, true)
		}},
		{label: "steer_boat", packet: "steer_boat", run: func(b *Bot) error { return b.SteerBoat(true, false) }},
		{label: "steer_vehicle", packet: "steer_vehicle", run: func(b *Bot) error {
			return b.SteerVehicle(0.5, 1, true, false)
		}},
		{label: "click_right", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotRight(1, 5) }},
		{label: "click_number", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotNumber(1, 5, 3) }},
		{label: "click_drop", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotDrop(1, 5) }},
		{label: "click_drop_stack", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotDropStack(1, 5) }},
		{label: "click_pick_all", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotPickAll(1, 5) }},
		{label: "click_middle", packet: "window_click", run: func(b *Bot) error { return b.ClickSlotMiddle(1, 5) }},
		{label: "window_click_generic", packet: "window_click", run: func(b *Bot) error {
			return b.WindowClick(1, 5, 0, session.ClickNormal, nil, session.EmptySlot())
		}},
		{label: "creative_slot", packet: "set_creative_slot", run: func(b *Bot) error {
			return b.SetCreativeSlot(36, session.ItemSlot(1, 2, nil))
		}},
		{label: "recipe_book", packet: "recipe_book", run: func(b *Bot) error { return b.RecipeBook(0, true, false) }},
		{label: "displayed_recipe", packet: "displayed_recipe", run: func(b *Bot) error {
			return b.DisplayedRecipe("minecraft:torch")
		}},
		{label: "slot_state", proto: 765, packet: "set_slot_state", run: func(b *Bot) error { return b.SetSlotState(1, 1, true) }},
		{label: "bundle_item", proto: 768, packet: "select_bundle_item", run: func(b *Bot) error {
			return b.SelectBundleItem(1, 2)
		}},
		{label: "advancement", packet: "advancement_tab", run: func(b *Bot) error { return b.AdvancementTab(0, &tab) }},
		{label: "name_item", packet: "name_item", run: func(b *Bot) error { return b.NameItem("名字") }},
		{label: "edit_book", packet: "edit_book", run: func(b *Bot) error { return b.EditBook(0, []string{"页"}, nil) }},
		{label: "update_sign", packet: "update_sign", run: func(b *Bot) error {
			return b.UpdateSign(1, 2, 3, true, [4]string{"a", "b", "c", "d"})
		}},
		{label: "beacon", packet: "set_beacon_effect", run: func(b *Bot) error {
			return b.SetBeaconEffect(&primary, nil)
		}},
		{label: "resource_pack", packet: "resource_pack_receive", run: func(b *Bot) error {
			return b.ResourcePackReceive(uuid, 1)
		}},
		{label: "generate_structure", packet: "generate_structure", run: func(b *Bot) error {
			return b.GenerateStructure(1, 2, 3, 4, true)
		}},
		{label: "query_block", packet: "query_block_nbt", run: func(b *Bot) error { return b.QueryBlockNBT(1, 2, 3, 4) }},
		{label: "query_entity", packet: "query_entity_nbt", run: func(b *Bot) error { return b.QueryEntityNBT(1, 2) }},
		{label: "difficulty", packet: "set_difficulty", run: func(b *Bot) error { return b.SetDifficulty("normal") }},
		{label: "lock_difficulty", packet: "lock_difficulty", run: func(b *Bot) error { return b.LockDifficulty(true) }},
		{label: "command_block", packet: "update_command_block", run: func(b *Bot) error {
			return b.UpdateCommandBlock(1, 2, 3, "say hi", 1, 0)
		}},
		{label: "command_minecart", packet: "update_command_block_minecart", run: func(b *Bot) error {
			return b.UpdateCommandBlockMinecart(7, "say cart", true)
		}},
		{label: "jigsaw", packet: "update_jigsaw_block", run: func(b *Bot) error {
			return b.UpdateJigsawBlock(1, 2, 3, "a", "b", "c", "d", "aligned", 0, 0)
		}},
		{label: "structure", packet: "update_structure_block", run: func(b *Bot) error {
			return b.UpdateStructureBlock(session.StructureBlockUpdate{X: 1, Y: 2, Z: 3, Name: "s"})
		}},
		{label: "gamemode", proto: 771, packet: "change_gamemode", run: func(b *Bot) error {
			return b.ChangeGameMode("creative")
		}},
		{label: "test_block", proto: 770, packet: "set_test_block", run: func(b *Bot) error {
			return b.SetTestBlock(1, 2, 3, 1, "m")
		}},
		{label: "debug_sub", proto: 773, packet: "debug_subscription_request", run: func(b *Bot) error {
			return b.DebugSubscription([]int32{0})
		}},
		{label: "custom_click", proto: 771, packet: "custom_click_action", run: func(b *Bot) error {
			return b.CustomClickAction("x", nil)
		}},
		{label: "tab_complete", packet: "tab_complete", run: func(b *Bot) error { return b.TabComplete(1, "/x") }},
		{label: "request_stats", packet: "client_command", run: func(b *Bot) error { return b.RequestStats() }},
		{label: "client_command", packet: "client_command", run: func(b *Bot) error { return b.ClientCommand("request_stats") }},
		{label: "pong", packet: "pong", run: func(b *Bot) error { return b.Pong(1) }},
		{label: "confirm_teleport", packet: "teleport_confirm", run: func(b *Bot) error { return b.ConfirmTeleport(2) }},
		{label: "keep_alive", packet: "keep_alive", run: func(b *Bot) error { return b.KeepAlive(3) }},
		{label: "tick_end", proto: 768, packet: "tick_end", run: func(b *Bot) error { return b.TickEnd() }},
		{label: "player_loaded", proto: 769, packet: "player_loaded", run: func(b *Bot) error { return b.PlayerLoaded() }},
		{label: "chunk_batch", proto: 768, packet: "chunk_batch_received", run: func(b *Bot) error {
			return b.ChunkBatchReceived(7)
		}},
		{label: "cookie", proto: 766, packet: "cookie_response", run: func(b *Bot) error {
			return b.CookieResponse("k", nil)
		}},
		{label: "message_ack", packet: "message_acknowledgement", run: func(b *Bot) error {
			return b.MessageAcknowledgement(2)
		}},
		{label: "chat_session", packet: "chat_session_update", run: func(b *Bot) error {
			return b.ChatSessionUpdate(uuid, 1, nil, nil)
		}},
		{label: "settings", packet: "settings", run: func(b *Bot) error {
			return b.SendSettings(session.ClientSettings{Locale: "zh_cn", ViewDistance: 2, SkinParts: 0x7f})
		}},
		{label: "abilities", packet: "abilities", run: func(b *Bot) error { return b.SendAbilities(0x04) }},
	}
	for _, tc := range cases {
		proto := tc.proto
		if proto == 0 {
			proto = 763
		}
		frames := tc.frames
		if frames == 0 {
			frames = 1
		}
		t.Run(tc.label, func(t *testing.T) {
			b, got, cleanup := newWireBot(t, proto)
			defer cleanup()
			if err := tc.run(b); err != nil {
				t.Fatalf("发送失败: %v", err)
			}
			want, ok := b.conn.Reg.PacketID("play", "toServer", tc.packet)
			if !ok {
				t.Fatalf("协议 %d 缺少包 %s", proto, tc.packet)
			}
			for i := 0; i < frames; i++ {
				select {
				case frame := <-got:
					if id := packetIDOf(t, frame); id != want {
						t.Fatalf("第 %d 帧 id=%d，期望 %d（%s）", i, id, want, tc.packet)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("第 %d 帧未到达", i)
				}
			}
		})
	}
}

// TestSetSneakingVersionSemantics 潜行在 770 及以前走 entity_action，771+ 只走 player_input。
func TestSetSneakingVersionSemantics(t *testing.T) {
	readIDs := func(t *testing.T, b *Bot, frames <-chan []byte, want ...string) {
		t.Helper()
		for i, name := range want {
			id, ok := b.conn.Reg.PacketID("play", "toServer", name)
			if !ok {
				t.Fatalf("缺少包 %s", name)
			}
			select {
			case frame := <-frames:
				if got := packetIDOf(t, frame); got != id {
					t.Fatalf("第 %d 帧 id=%d，期望 %d（%s）", i, got, id, name)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("第 %d 帧未到达（%s）", i, name)
			}
		}
	}
	for _, tc := range []struct {
		proto int32
		want  []string
	}{
		{763, []string{"entity_action"}},
		{768, []string{"entity_action", "player_input"}},
		{771, []string{"player_input"}},
		{774, []string{"player_input"}},
	} {
		b, frames, cleanup := newWireBot(t, tc.proto)
		if err := b.SetSneaking(true); err != nil {
			t.Fatalf("%d SetSneaking(true): %v", tc.proto, err)
		}
		if !b.Sneaking() {
			t.Errorf("%d 潜行状态未记录", tc.proto)
		}
		readIDs(t, b, frames, tc.want...)
		if err := b.SetSneaking(false); err != nil {
			t.Fatalf("%d SetSneaking(false): %v", tc.proto, err)
		}
		switch {
		case tc.proto >= 771:
			readIDs(t, b, frames, "player_input")
		case tc.proto >= 768:
			readIDs(t, b, frames, "entity_action", "player_input")
		default:
			readIDs(t, b, frames, "entity_action")
		}
		cleanup()
	}
}

// TestSetFlyingPreservesAbilityFlags 飞行位只改 0x02，其余服务端能力位保持。
func TestSetFlyingPreservesAbilityFlags(t *testing.T) {
	b, frames, cleanup := newWireBot(t, 763)
	defer cleanup()
	b.mu.Lock()
	b.abilitiesFlags = 0x04 // 服务端允许飞行
	b.abilitiesKnown = true
	b.mu.Unlock()
	if err := b.SetFlying(true); err != nil {
		t.Fatalf("SetFlying(true): %v", err)
	}
	<-frames
	flags, flying, known := b.Abilities()
	if flags != 0x06 || !flying || !known {
		t.Fatalf("abilities=%#x flying=%v known=%v，期望 0x06/true/true", flags, flying, known)
	}
	if err := b.SetFlying(false); err != nil {
		t.Fatalf("SetFlying(false): %v", err)
	}
	<-frames
	if flags, flying, _ := b.Abilities(); flags != 0x04 || flying {
		t.Fatalf("abilities=%#x flying=%v，期望 0x04/false", flags, flying)
	}
}

// TestSendIfSupportedRejectsMissing 不存在的包必须显式报错。
func TestSendIfSupportedRejectsMissing(t *testing.T) {
	b, _, cleanup := newWireBot(t, 763)
	defer cleanup()
	if err := b.SendIfSupported("tick_end", nil); err == nil {
		t.Fatal("763 的 tick_end 应返回不支持错误")
	}
}
