package bot

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wcpe/mcproto/session"
)

// VanillaOp 执行一个命名原版操作，args 为 JSON 对象。
// JM 场景 bot_op、脚本与 IPC 共用此入口：参数严格校验（未知字段拒绝），
// 返回结构化结果供动作账本断言；未知 op 明确失败。
func (b *Bot) VanillaOp(name string, args json.RawMessage) (any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("bot_op 缺少 op")
	}
	switch name {
	case "send":
		var a struct {
			Name   string         `json:"name"`
			Values map[string]any `json:"values"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.Name) == "" {
			return nil, fmt.Errorf("send 缺少 name")
		}
		return opAck(name, map[string]any{"sent": a.Name}), b.Send(a.Name, a.Values)
	case "inventory":
		if b.Inventory == nil {
			return nil, fmt.Errorf("背包跟踪未启用")
		}
		return b.Inventory.Summary(), nil
	case "state":
		x, y, z := b.Position()
		return map[string]any{
			"entityId": b.OwnEntityID(), "x": x, "y": y, "z": z,
			"health": b.Health(), "windowId": b.WindowID(),
			"sneaking": b.Sneaking(), "flying": b.Flying(),
		}, nil
	case "chat":
		var a struct {
			Message string `json:"message"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.Chat(a.Message)
	case "command":
		var a struct {
			Command string `json:"command"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.Command(a.Command)
	case "set_sneaking":
		var a struct {
			On bool `json:"on"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"on": a.On}), b.SetSneaking(a.On)
	case "set_sprinting":
		var a struct {
			On bool `json:"on"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"on": a.On}), b.SetSprinting(a.On)
	case "set_flying":
		var a struct {
			On bool `json:"on"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"on": a.On}), b.SetFlying(a.On)
	case "send_abilities":
		var a struct {
			Flags int8 `json:"flags"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"flags": a.Flags}), b.SendAbilities(a.Flags)
	case "send_on_ground":
		var a struct {
			OnGround bool `json:"onGround"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SendOnGround(a.OnGround)
	case "send_player_input":
		var a struct {
			Inputs uint8 `json:"inputs"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"inputs": a.Inputs}), b.SendPlayerInput(a.Inputs)
	case "entity_action":
		var a struct {
			Action string `json:"action"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"action": a.Action}), b.EntityAction(a.Action)
	case "leave_bed":
		return opAck(name, nil), b.LeaveBed()
	case "start_riding_jump":
		return opAck(name, nil), b.StartRidingJump()
	case "stop_riding_jump":
		return opAck(name, nil), b.StopRidingJump()
	case "open_mount_inventory":
		return opAck(name, nil), b.OpenMountInventory()
	case "start_elytra_fly":
		return opAck(name, nil), b.StartElytraFly()
	case "swing":
		return opAck(name, nil), b.SwingArm()
	case "swing_offhand":
		return opAck(name, nil), b.SwingArmOffhand()
	case "drop_item":
		return opAck(name, nil), b.DropItem()
	case "drop_stack":
		return opAck(name, nil), b.DropStack()
	case "swap_hands":
		return opAck(name, nil), b.SwapHands()
	case "release_use_item":
		return opAck(name, nil), b.ReleaseUseItem()
	case "move":
		var a struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
			Z float64 `json:"z"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionMove, X: a.X, Y: a.Y, Z: a.Z})
	case "look_move":
		var a struct {
			X     float64 `json:"x"`
			Y     float64 `json:"y"`
			Z     float64 `json:"z"`
			Yaw   float32 `json:"yaw"`
			Pitch float32 `json:"pitch"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionLookMove, X: a.X, Y: a.Y, Z: a.Z, Yaw: a.Yaw, Pitch: a.Pitch})
	case "move_to":
		var a struct {
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
			Z      float64 `json:"z"`
			Radius float64 `json:"radius"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		if a.Radius == 0 {
			a.Radius = .6
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionMoveTo, X: a.X, Y: a.Y, Z: a.Z, Radius: a.Radius})
	case "look":
		var a struct {
			Yaw   float32 `json:"yaw"`
			Pitch float32 `json:"pitch"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionLook, Yaw: a.Yaw, Pitch: a.Pitch})
	case "use_item":
		var a struct {
			Hand int32 `json:"hand"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionUseItem, Hand: a.Hand})
	case "held_item":
		var a struct {
			Slot int16 `json:"slot"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"slot": a.Slot}), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionSwitchItem, Slot: a.Slot})
	case "attack":
		var a struct {
			EntityID int32 `json:"entityId"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"entityId": a.EntityID}), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionAttack, EntityID: a.EntityID})
	case "interact_entity":
		var a struct {
			Hand     int32 `json:"hand"`
			EntityID int32 `json:"entityId"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, map[string]any{"entityId": a.EntityID}), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionInteractEntity, EntityID: a.EntityID, Hand: a.Hand})
	case "interact_at":
		var a struct {
			EntityID int32   `json:"entityId"`
			X        float32 `json:"x"`
			Y        float32 `json:"y"`
			Z        float32 `json:"z"`
			Hand     int32   `json:"hand"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionInteractAt, EntityID: a.EntityID, X: float64(a.X), Y: float64(a.Y), Z: float64(a.Z), Hand: a.Hand})
	case "dig", "place", "interact":
		var a struct {
			X    int32 `json:"x"`
			Y    int32 `json:"y"`
			Z    int32 `json:"z"`
			Face int32 `json:"face"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: name, X: float64(a.X), Y: float64(a.Y), Z: float64(a.Z), Face: a.Face})
	case "respawn":
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionRespawn})
	case "close_window":
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionCloseWindow, WindowID: uint8(b.WindowID())})
	case "click_slot":
		var a struct {
			Slot   int16 `json:"slot"`
			Button int8  `json:"button"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionClickSlot, WindowID: uint8(b.WindowID()), Slot: a.Slot, Button: a.Button})
	case "attack_nearest":
		if err := b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionAttack, Nearest: true}); err != nil {
			return nil, err
		}
		return opAck(name, nil), nil
	case "attack_nearest_hostile":
		if err := b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionAttack, Nearest: true, Hostile: true}); err != nil {
			return nil, err
		}
		return opAck(name, nil), nil
	case "use_item_on_block":
		var a struct {
			Hand        int32   `json:"hand"`
			X           int32   `json:"x"`
			Y           int32   `json:"y"`
			Z           int32   `json:"z"`
			Face        int32   `json:"face"`
			CursorX     float32 `json:"cursorX"`
			CursorY     float32 `json:"cursorY"`
			CursorZ     float32 `json:"cursorZ"`
			InsideBlock bool    `json:"insideBlock"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ExecuteAction(context.Background(), ActionRequest{
			Kind: ActionUseItemOnBlock, Hand: a.Hand, X: float64(a.X), Y: float64(a.Y), Z: float64(a.Z), Face: a.Face,
			CursorX: a.CursorX, CursorY: a.CursorY, CursorZ: a.CursorZ, InsideBlock: a.InsideBlock,
		})
	case "pick_item":
		var a struct {
			Slot int32 `json:"slot"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.PickItem(a.Slot)
	case "pick_item_from_block":
		var a struct {
			X           int32 `json:"x"`
			Y           int32 `json:"y"`
			Z           int32 `json:"z"`
			IncludeData bool  `json:"includeData"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.PickItemFromBlock(a.X, a.Y, a.Z, a.IncludeData)
	case "pick_item_from_entity":
		var a struct {
			EntityID    int32 `json:"entityId"`
			IncludeData bool  `json:"includeData"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.PickItemFromEntity(a.EntityID, a.IncludeData)
	case "click":
		var a struct {
			WindowID uint8 `json:"windowId"`
			Slot     int16 `json:"slot"`
			Button   int8  `json:"button"`
			Mode     int32 `json:"mode"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		if a.Mode < 0 || a.Mode > 6 {
			return nil, fmt.Errorf("click mode 必须在 0..6")
		}
		return opAck(name, nil), b.WindowClick(a.WindowID, a.Slot, a.Button, session.ClickMode(a.Mode), nil, session.EmptySlot())
	case "creative_slot":
		var a struct {
			Slot int16          `json:"slot"`
			Item map[string]any `json:"item"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SetCreativeSlot(a.Slot, a.Item)
	case "recipe_book":
		var a struct {
			BookID int32 `json:"bookId"`
			Open   bool  `json:"open"`
			Filter bool  `json:"filter"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.RecipeBook(a.BookID, a.Open, a.Filter)
	case "displayed_recipe":
		var a struct {
			Recipe any `json:"recipe"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.DisplayedRecipe(normalizeRecipeArg(a.Recipe))
	case "name_item":
		var a struct {
			Name string `json:"name"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.NameItem(a.Name)
	case "edit_book":
		var a struct {
			Hand  int32    `json:"hand"`
			Pages []string `json:"pages"`
			Title *string  `json:"title"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.EditBook(a.Hand, a.Pages, a.Title)
	case "update_sign":
		var a struct {
			X     int32    `json:"x"`
			Y     int32    `json:"y"`
			Z     int32    `json:"z"`
			Front bool     `json:"front"`
			Lines []string `json:"lines"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		if len(a.Lines) != 4 {
			return nil, fmt.Errorf("update_sign 需要 4 行文本")
		}
		var lines [4]string
		copy(lines[:], a.Lines)
		return opAck(name, nil), b.UpdateSign(a.X, a.Y, a.Z, a.Front, lines)
	case "beacon":
		var a struct {
			Primary   *int32 `json:"primary"`
			Secondary *int32 `json:"secondary"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SetBeaconEffect(a.Primary, a.Secondary)
	case "resource_pack":
		var a struct {
			UUID   string `json:"uuid"`
			Result int32  `json:"result"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		var uuid [16]byte
		// 旧版应答只有状态。兼容旧客户端显式传入的有效 UUID，但不写入旧版帧。
		if resourcePackUUID(b.Protocol) || a.UUID != "" {
			parsed, err := parseUUIDArg(a.UUID)
			if err != nil {
				return nil, fmt.Errorf("资源包 UUID 无效")
			}
			uuid = parsed
		}
		return opAck(name, nil), b.ResourcePackReceive(uuid, a.Result)
	case "advancement_tab":
		var a struct {
			Action int32   `json:"action"`
			TabID  *string `json:"tabId"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.AdvancementTab(a.Action, a.TabID)
	case "tab_complete":
		var a struct {
			TransactionID int32  `json:"transactionId"`
			Text          string `json:"text"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.TabComplete(a.TransactionID, a.Text)
	case "request_stats":
		return opAck(name, nil), b.RequestStats()
	case "pong":
		var a struct {
			ID int64 `json:"id"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.Pong(a.ID)
	case "keep_alive":
		var a struct {
			ID int64 `json:"id"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.KeepAlive(a.ID)
	case "confirm_teleport":
		var a struct {
			ID int32 `json:"id"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ConfirmTeleport(a.ID)
	case "message_ack":
		var a struct {
			Count int32 `json:"count"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.MessageAcknowledgement(a.Count)
	case "cookie_response":
		var a struct {
			Key         string `json:"key"`
			ValueBase64 string `json:"valueBase64"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		var value []byte
		if a.ValueBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(a.ValueBase64)
			if err != nil {
				return nil, fmt.Errorf("cookie valueBase64 无效: %w", err)
			}
			value = decoded
		}
		return opAck(name, nil), b.CookieResponse(a.Key, value)
	case "tick_end":
		return opAck(name, nil), b.TickEnd()
	case "player_loaded":
		return opAck(name, nil), b.PlayerLoaded()
	case "chunk_batch_received":
		var a struct {
			ChunksPerTick float32 `json:"chunksPerTick"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ChunkBatchReceived(a.ChunksPerTick)
	case "vehicle_move":
		var a struct {
			X        float64 `json:"x"`
			Y        float64 `json:"y"`
			Z        float64 `json:"z"`
			Yaw      float32 `json:"yaw"`
			Pitch    float32 `json:"pitch"`
			OnGround bool    `json:"onGround"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.VehicleMove(a.X, a.Y, a.Z, a.Yaw, a.Pitch, a.OnGround)
	case "steer_boat":
		var a struct {
			Left  bool `json:"left"`
			Right bool `json:"right"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SteerBoat(a.Left, a.Right)
	case "steer_vehicle":
		var a struct {
			Sideways float32 `json:"sideways"`
			Forward  float32 `json:"forward"`
			Jump     bool    `json:"jump"`
			Sneak    bool    `json:"sneak"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SteerVehicle(a.Sideways, a.Forward, a.Jump, a.Sneak)
	case "spectate":
		var a struct {
			Target string `json:"target"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		uuid, err := parseUUIDArg(a.Target)
		if err != nil {
			return nil, err
		}
		return opAck(name, nil), b.Spectate(uuid)
	case "set_slot_state":
		var a struct {
			SlotID   int32 `json:"slotId"`
			WindowID uint8 `json:"windowId"`
			State    bool  `json:"state"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SetSlotState(a.SlotID, a.WindowID, a.State)
	case "select_bundle_item":
		var a struct {
			SlotID int32 `json:"slotId"`
			Index  int32 `json:"index"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SelectBundleItem(a.SlotID, a.Index)
	case "set_difficulty":
		var a struct {
			Difficulty string `json:"difficulty"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SetDifficulty(a.Difficulty)
	case "lock_difficulty":
		var a struct {
			Locked bool `json:"locked"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.LockDifficulty(a.Locked)
	case "query_block_nbt":
		var a struct {
			TransactionID int32 `json:"transactionId"`
			X             int32 `json:"x"`
			Y             int32 `json:"y"`
			Z             int32 `json:"z"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.QueryBlockNBT(a.TransactionID, a.X, a.Y, a.Z)
	case "query_entity_nbt":
		var a struct {
			TransactionID int32 `json:"transactionId"`
			EntityID      int32 `json:"entityId"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.QueryEntityNBT(a.TransactionID, a.EntityID)
	case "generate_structure":
		var a struct {
			X           int32 `json:"x"`
			Y           int32 `json:"y"`
			Z           int32 `json:"z"`
			Levels      int32 `json:"levels"`
			KeepJigsaws bool  `json:"keepJigsaws"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.GenerateStructure(a.X, a.Y, a.Z, a.Levels, a.KeepJigsaws)
	case "change_gamemode":
		var a struct {
			Mode string `json:"mode"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.ChangeGameMode(a.Mode)
	case "set_test_block":
		var a struct {
			X       int32  `json:"x"`
			Y       int32  `json:"y"`
			Z       int32  `json:"z"`
			Mode    int32  `json:"mode"`
			Message string `json:"message"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.SetTestBlock(a.X, a.Y, a.Z, a.Mode, a.Message)
	case "debug_subscription":
		var a struct {
			Subscriptions []int32 `json:"subscriptions"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.DebugSubscription(a.Subscriptions)
	case "custom_click_action":
		var a struct {
			ID  string `json:"id"`
			NBT any    `json:"nbt"`
		}
		if err := decodeOpArgs(args, &a); err != nil {
			return nil, err
		}
		return opAck(name, nil), b.CustomClickAction(a.ID, a.NBT)
	default:
		return nil, fmt.Errorf("未知 bot_op %q", name)
	}
}

func opAck(name string, extra map[string]any) map[string]any {
	if extra == nil {
		extra = map[string]any{}
	}
	extra["op"] = name
	return extra
}

// decodeOpArgs 严格解码参数：未知字段与尾随内容都拒绝。
func decodeOpArgs(raw json.RawMessage, out any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		trimmed = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("bot_op 参数无效: %w", err)
	}
	if decoder.More() {
		return fmt.Errorf("bot_op 参数含多余内容")
	}
	return nil
}

// parseUUIDArg 接受带/不带连字符的 32 位十六进制 UUID。
func parseUUIDArg(raw string) ([16]byte, error) {
	var uuid [16]byte
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
	decoded, err := hex.DecodeString(normalized)
	if err != nil || len(decoded) != 16 {
		return uuid, fmt.Errorf("uuid 无效: %q", raw)
	}
	copy(uuid[:], decoded)
	return uuid, nil
}

// normalizeRecipeArg 把 JSON 数字归一为 int64；字符串配方标识符原样保留。
func normalizeRecipeArg(value any) any {
	if number, ok := value.(float64); ok && number == float64(int64(number)) {
		return int64(number)
	}
	return value
}
