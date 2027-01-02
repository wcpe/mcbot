package bot

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestOldWindowActionsAndOffhand(t *testing.T) {
	b, frames, cleanup := newWireBot(t, 4)
	defer cleanup()
	for _, r := range []ActionRequest{
		{Kind: ActionUseItem, Hand: 1}, {Kind: ActionInteractEntity, Hand: 1, EntityID: 5}, {Kind: ActionInteractAt, EntityID: 5},
	} {
		var e *ActionError
		if err := b.ExecuteAction(context.Background(), r); !errors.As(err, &e) || e.Code != ActionErrorUnsupported {
			t.Fatalf("%s 未说明协议不支持 %v", r.Kind, err)
		}
	}
	b.observeState("login", []byte{0, 0, 0, 0, 0, 0, 0, 1, 4, 'f', 'l', 'a', 't'})
	if !b.HasOwnEntityID() || b.OwnEntityID() != 0 || b.State().Dimension != "minecraft:overworld" {
		t.Fatal("有效的零编号或主世界没有识别")
	}
	if err := b.SetSprinting(true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := b.ClickWindowSlot(1, 5, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range [][]byte{
		{10, 11, 0, 0, 0, 0, 4, 0, 0, 0, 0},
		{10, 14, 1, 0, 5, 0, 0, 1, 0, 255, 255},
		{10, 14, 1, 0, 5, 0, 0, 2, 0, 255, 255},
	} {
		select {
		case frame := <-frames:
			if !bytes.Equal(frame, want) {
				t.Fatalf("动作帧为 %x，期望 %x", frame, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("未收到期望动作帧")
		}
	}
}

func TestWorldDimensionOffsetAndBlockUpdate(t *testing.T) {
	b, _, cleanup := newWireBot(t, 779)
	defer cleanup()
	b.World = NewWorldStore()
	var heights [256]int16
	heights[0] = 7
	body := chunkBody(0, 0, typedHeightmapArray(heightmapTestEntry{kind: 4, longs: encodeHeightmapLongs(&heights)}))
	for world, want := range map[string]float64{"minecraft:overworld": 7, "minecraft:the_end": 71, "minecraft:the_nether": 71} {
		b.dimension = world
		b.observeChunk("map_chunk", body)
		if got, ok := b.World.GroundY(.5, .5); !ok || got != want {
			t.Errorf("%s 高度 %f，期望 %f", world, got, want)
		}
	}
}

func TestInventoryIsolationAndInvalidUpdates(t *testing.T) {
	tr := NewInventoryTracker()
	info := map[string]any{"display": map[string]any{"Name": "initial"}}
	item := session.ItemSlot(10, 2, info)
	tr.Apply("window_items", map[string]any{"windowId": uint8(1), "stateId": int32(3), "items": []any{item}, "carriedItem": item})
	info["display"].(map[string]any)["Name"] = "changed"
	got, _ := tr.Slot(1, 0)
	tag := got.(map[string]any)["nbtData"].(map[string]any)["display"].(map[string]any)
	if tag["Name"] != "initial" {
		t.Error("调用方修改了内部状态")
	}
	got.(map[string]any)["itemId"] = int64(42)
	if again, _ := tr.Slot(1, 0); again.(map[string]any)["itemId"] != int64(10) {
		t.Error("快照可写回内部状态")
	}
	for _, n := range []int64{-3, 32768, 65536, 1} {
		tr.Apply("set_slot", map[string]any{"windowId": 1, "slot": n, "stateId": 9, "item": session.EmptySlot()})
	}
	state, count, slots, _, _ := tr.Window(1)
	if state != 3 || count != 1 || len(slots) != 1 {
		t.Fatal("错误更新污染状态")
	}
	b := Bot{Inventory: tr, windowID: 1, health: 5, abilitiesKnown: true, dimension: "previous", onGround: true}
	b.resetWorld()
	if _, _, _, _, ok := tr.Window(1); ok || b.dimension != "" || b.abilitiesKnown || b.onGround {
		t.Fatal("切换后保留旧视图")
	}
}

func TestSubscriptionMaySubscribeAgain(t *testing.T) {
	b := new(Bot)
	n := 0
	b.SubscribePayload("test:ch", func(string, []byte) bool {
		b.SubscribePayload("test:ch", func(string, []byte) bool { n++; return false })
		return false
	})
	done := make(chan struct{})
	go func() { defer close(done); b.dispatchPayload("test:ch", nil); b.dispatchPayload("test:ch", nil) }()
	select {
	case <-done:
		if n != 1 {
			t.Fatalf("快照派发 %d", n)
		}
	case <-time.After(time.Second):
		t.Fatal("订阅回调重入时死锁")
	}
}

func TestLegacyInventoryIDs(t *testing.T) {
	tr := NewInventoryTracker()
	item := map[string]any{"blockId": int16(1), "itemCount": int8(3)}
	tr.Apply("window_items", map[string]any{"windowId": uint8(0), "items": []any{map[string]any{"blockId": int16(-1)}, item}, "carriedItem": item})
	_, _, slots, cursor, ok := tr.Window(0)
	id, idOK := ItemID(slots[1])
	n, countOK := ItemCount(cursor)
	if !ok || len(slots) != 1 || !idOK || id != 1 || !countOK || n != 3 {
		t.Fatal("旧式物品、空槽或光标未保留")
	}
}

func TestLegacyTransactionSurvivesInventoryUpdate(t *testing.T) {
	b := Bot{Protocol: 47, Inventory: NewInventoryTracker()}
	if b.currentWindowState(0) != 1 {
		t.Fatal("未分配初始交易号")
	}
	b.applyInventory(inventoryUpdate{kind: "items", id: 0, items: []any{nil}})
	if b.currentWindowState(0) != 2 {
		t.Fatal("服务端背包同步重置了点击交易号")
	}
}

func TestLegacyChannelFormat(t *testing.T) {
	if registrationName(47, true) != "REGISTER" || registrationName(340, false) != "UNREGISTER" || !validRegistration(4, "MC|Brand") || validRegistration(47, "REGISTER") || validRegistration(4, "1234567890123456789😀") || validRegistration(393, "MC|Brand") {
		t.Fatal("频道声明与协议不符")
	}
}

// 独立构造旧定点、普通和带插值步的实体移动包，验证所有稳定协议都能更新相同的追踪状态。
func TestMovementEventsEveryProtocol(t *testing.T) {
	reg := version.NewRegistry()
	for _, p := range data.Versions {
		r, err := reg.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		conn := session.NewVersionedConn(nil, r, p)
		tracker := NewEntityTrackerForVersion(p)
		tracker.HandlePacket("spawn_entity", map[string]any{"entityId": int32(42), "type": int32(1), "z": int32(0)})
		for _, name := range []string{"rel_entity_move", "entity_move_look"} {
			body := []byte{42}
			if p < 47 {
				body = []byte{0, 0, 0, 42}
			}
			switch {
			case p <= 47:
				body = append(body, 32, 224, 16)
			case p >= 777:
				body = append(body, 5)
				if p >= 778 {
					body = append(body, 1)
				}
				body = append(body, 1, 16, 0, 0, 0, 0, 0, 2, 0, 0, 240, 0, 8, 0)
			default:
				body = append(body, 16, 0, 240, 0, 8, 0)
			}
			if name == "entity_move_look" {
				body = append(body, 64, 224)
			}
			if p >= 47 && p < 777 {
				body = append(body, 1)
			}
			event, ok, err := conn.DecodeEntityEvent(name, body)
			if !ok || err != nil {
				t.Fatalf("协议 %d %s 解码失败 %v", p, name, err)
			}
			tracker.ApplyMovement(&event)
			if _, _, err := conn.DecodeEntityEvent(name, body[:len(body)-1]); err == nil {
				t.Fatalf("协议 %d 接受截断包", p)
			}
		}
		got, ok := tracker.Get(42)
		if !ok || got.X != 2 || got.Y != -2 || got.Z != 1 || got.Yaw != 90 || got.Pitch != -45 || got.OnGround != (p >= 47) {
			t.Fatalf("协议 %d 移动结果异常 %+v", p, got)
		}
	}
}

func BenchmarkTrackedMovement(b *testing.B) {
	reg, err := version.NewRegistry().Load(763)
	if err != nil {
		b.Fatal(err)
	}
	conn := session.NewVersionedConn(nil, reg, 763)
	tracker := NewEntityTrackerForVersion(763)
	tracker.HandlePacket("spawn_entity", map[string]any{"entityId": int32(42), "type": int32(1), "z": int32(0)})
	body := []byte{42, 16, 0, 0, 0, 0, 0, 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		event, ok, err := conn.DecodeEntityEvent("rel_entity_move", body)
		if !ok || err != nil {
			b.Fatal(err)
		}
		tracker.ApplyMovement(&event)
	}
	b.StopTimer()
	if e, ok := tracker.Get(42); !ok || e.X != float64(b.N) {
		b.Fatal("实体位移未累积")
	}
}

func TestEntityInteractionHandOnWire(t *testing.T) {
	b, frames, closeBot := newWireBot(t, 763)
	defer closeBot()
	for _, tc := range []struct {
		name string
		hand byte
		run  func() error
	}{
		{"sdk", 1, func() error {
			return b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionInteractEntity, EntityID: 7, Hand: 1})
		}},
		{"vanilla", 1, func() error { _, err := b.VanillaOp("interact_entity", []byte(`{"entityId":7,"hand":1}`)); return err }},
		{"default", 0, func() error { return b.InteractEntity(7) }},
	} {
		if err := tc.run(); err != nil {
			t.Errorf("%s 请求失败 %v", tc.name, err)
			continue
		}
		select {
		case frame := <-frames:
			// 长度、包号、实体编号、右键、手、潜行。
			if !bytes.Equal(frame, []byte{5, 0x10, 7, 0, tc.hand, 0}) {
				t.Errorf("%s 手部字段错误 %x", tc.name, frame)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("未收到实体交互包")
		}
	}
}

func TestAbilitiesDispatchAndReset(t *testing.T) {
	vc, peer := newPluginTestSession(t, 763, 64)
	b := &Bot{Protocol: 763, conn: vc, reg: vc.Reg, closed: make(chan struct{}), spawnCh: make(chan struct{})}
	go b.Run()
	defer func() { b.Close(); <-b.Done() }()
	// 对端下发允许飞行且正在飞行，随后用保活回执确认收包循环已经消费前帧。
	syncState := func(frame []byte) {
		sendPluginFrame(t, peer, frame)
		sendPluginFrame(t, peer, []byte{0x23, 1, 2, 3, 4, 5, 6, 7, 8})
		expectPluginFrame(t, peer, []byte{0x12, 1, 2, 3, 4, 5, 6, 7, 8})
	}
	syncState([]byte{0x34, 6, 0x3d, 0x4c, 0xcc, 0xcd, 0x3d, 0xcc, 0xcc, 0xcd})
	if flags, flying, known := b.Abilities(); !known || !flying || flags != 6 {
		t.Fatalf("未应用服务端能力 %d %v %v", flags, flying, known)
	}
	syncState([]byte{0x34, 0})
	if flags, _, _ := b.Abilities(); flags != 6 {
		t.Error("截断包覆盖了能力")
	}
	b.resetWorld()
	if flags, flying, known := b.Abilities(); known || flying || flags != 0 {
		t.Fatal("切换后仍有旧飞行能力")
	}
}

func TestFailedAbilitiesSendPreservesState(t *testing.T) {
	b, _, closeBot := newWireBot(t, 763)
	b.abilitiesFlags, b.abilitiesKnown = 4, true
	closeBot()
	if err := b.SetFlying(true); err == nil {
		t.Fatal("关闭的连接不应接受飞行切换")
	}
	if flags, flying, known := b.Abilities(); flags != 4 || flying || !known {
		t.Fatal("入队失败覆盖了能力状态")
	}
}
