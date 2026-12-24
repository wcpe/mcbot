package bot

import (
	"encoding/json"
	"testing"
)

// TestVanillaOpDispatch 每个命名原版操作都能经统一入口真实发送，
// 并返回可断言的 op 结果；版本专属操作在引入版本上覆盖。
func TestVanillaOpDispatch(t *testing.T) {
	cases := []struct {
		op    string
		proto int32
		args  string
	}{
		{"send", 763, `{"name":"tab_complete","values":{"transactionId":1,"text":"/x"}}`},
		{"state", 763, `{}`},
		{"chat", 763, `{"message":"hello"}`},
		{"command", 763, `{"command":"me hi"}`},
		{"set_sneaking", 763, `{"on":true}`},
		{"set_sprinting", 763, `{"on":true}`},
		{"set_flying", 763, `{"on":false}`},
		{"send_abilities", 763, `{"flags":0}`},
		{"send_on_ground", 763, `{"onGround":true}`},
		{"send_player_input", 768, `{"inputs":1}`},
		{"entity_action", 763, `{"action":"start_sprinting"}`},
		{"leave_bed", 763, `{}`},
		{"start_riding_jump", 763, `{}`},
		{"stop_riding_jump", 763, `{}`},
		{"open_mount_inventory", 763, `{}`},
		{"start_elytra_fly", 763, `{}`},
		{"swing", 763, `{}`},
		{"swing_offhand", 763, `{}`},
		{"drop_item", 763, `{}`},
		{"drop_stack", 763, `{}`},
		{"swap_hands", 763, `{}`},
		{"release_use_item", 763, `{}`},
		{"use_item", 763, `{"hand":0}`},
		{"held_item", 763, `{"slot":0}`},
		{"attack", 763, `{"entityId":1}`},
		{"interact_entity", 763, `{"entityId":1}`},
		{"interact_at", 763, `{"entityId":1,"x":0.5,"y":1,"z":0.5,"hand":0}`},
		{"use_item_on_block", 763, `{"hand":0,"x":1,"y":2,"z":3,"face":1,"cursorX":0.5,"cursorY":0.5,"cursorZ":0.5,"insideBlock":false}`},
		{"pick_item", 763, `{"slot":0}`},
		{"pick_item_from_block", 769, `{"x":1,"y":2,"z":3,"includeData":true}`},
		{"pick_item_from_entity", 769, `{"entityId":5,"includeData":false}`},
		{"click", 763, `{"windowId":1,"slot":5,"button":0,"mode":0}`},
		{"creative_slot", 763, `{"slot":36,"item":{"present":true,"itemId":1,"itemCount":1}}`},
		{"recipe_book", 763, `{"bookId":0,"open":true,"filter":false}`},
		{"displayed_recipe", 763, `{"recipe":"minecraft:torch"}`},
		{"name_item", 763, `{"name":"新名字"}`},
		{"edit_book", 763, `{"hand":0,"pages":["第一页"],"title":"书"}`},
		{"update_sign", 763, `{"x":1,"y":2,"z":3,"front":true,"lines":["a","b","c","d"]}`},
		{"beacon", 763, `{"primary":1}`},
		{"resource_pack", 763, `{"uuid":"00112233-4455-6677-8899-aabbccddeeff","result":1}`},
		{"advancement_tab", 763, `{"action":1}`},
		{"tab_complete", 763, `{"transactionId":1,"text":"/x"}`},
		{"request_stats", 763, `{}`},
		{"pong", 763, `{"id":1}`},
		{"keep_alive", 763, `{"id":1}`},
		{"confirm_teleport", 763, `{"id":1}`},
		{"message_ack", 763, `{"count":1}`},
		{"cookie_response", 766, `{"key":"k","valueBase64":""}`},
		{"tick_end", 768, `{}`},
		{"player_loaded", 769, `{}`},
		{"chunk_batch_received", 768, `{"chunksPerTick":7}`},
		{"vehicle_move", 763, `{"x":1,"y":2,"z":3,"yaw":45,"pitch":10,"onGround":true}`},
		{"steer_boat", 763, `{"left":true,"right":false}`},
		{"steer_vehicle", 763, `{"sideways":0.5,"forward":1,"jump":true,"sneak":false}`},
		{"spectate", 763, `{"target":"00112233-4455-6677-8899-aabbccddeeff"}`},
		{"set_slot_state", 765, `{"slotId":1,"windowId":0,"state":true}`},
		{"select_bundle_item", 768, `{"slotId":1,"index":2}`},
		{"set_difficulty", 763, `{"difficulty":"normal"}`},
		{"lock_difficulty", 763, `{"locked":true}`},
		{"query_block_nbt", 763, `{"transactionId":1,"x":1,"y":2,"z":3}`},
		{"query_entity_nbt", 763, `{"transactionId":1,"entityId":2}`},
		{"generate_structure", 763, `{"x":1,"y":2,"z":3,"levels":4,"keepJigsaws":true}`},
		{"change_gamemode", 771, `{"mode":"creative"}`},
		{"set_test_block", 770, `{"x":1,"y":2,"z":3,"mode":1,"message":"m"}`},
		{"debug_subscription", 773, `{"subscriptions":[0,1]}`},
		{"custom_click_action", 771, `{"id":"test:action"}`},
	}
	for _, tc := range cases {
		t.Run(tc.op, func(t *testing.T) {
			proto := tc.proto
			if proto == 0 {
				proto = 763
			}
			b, _, cleanup := newWireBot(t, proto)
			defer cleanup()
			result, err := b.VanillaOp(tc.op, json.RawMessage(tc.args))
			if err != nil {
				t.Fatalf("%s 执行失败: %v", tc.op, err)
			}
			if result == nil {
				t.Fatalf("%s 未返回结果", tc.op)
			}
		})
	}
}

// TestVanillaOpInventory 读取可选的窗口状态摘要。
func TestVanillaOpInventory(t *testing.T) {
	b, _, cleanup := newWireBot(t, 763)
	defer cleanup()
	if _, err := b.VanillaOp("inventory", nil); err == nil {
		t.Fatal("未启用跟踪时应报错")
	}
	b.Inventory = NewInventoryTracker()
	b.Inventory.Apply("window_items", map[string]any{
		"windowId": uint8(0), "stateId": int32(1),
		"items":      []any{item(1, 64), nil, item(2, 1)},
		"cursorItem": nil,
	})
	result, err := b.VanillaOp("inventory", nil)
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	summary := result.(map[string]any)
	windows, _ := summary["windows"].([]any)
	if summary["enabled"] != true || len(windows) != 1 {
		t.Fatalf("summary=%v", summary)
	}
}

// TestVanillaOpRejects 未知 op、未知参数、缺目标都必须失败而不是静默成功。
func TestVanillaOpRejects(t *testing.T) {
	b, _, cleanup := newWireBot(t, 763)
	defer cleanup()
	for _, tc := range []struct {
		name string
		op   string
		args string
	}{
		{"unknown_op", "no-such-op", `{}`},
		{"unknown_arg", "set_sneaking", `{"on":true,"extra":1}`},
		{"bad_json_type", "held_item", `{"slot":"x"}`},
		{"no_target", "attack_nearest", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := b.VanillaOp(tc.op, json.RawMessage(tc.args)); err == nil {
				t.Fatalf("%s 应失败", tc.op)
			}
		})
	}
}
