package bot

import (
	"strings"
	"testing"
	"time"
)

func TestWorldResetClearsWindowAndEntity(t *testing.T) {
	b, _, _, _ := newMotionLoadedTestBot(t, 763, newFlatGroundWorld())
	b.windowID, b.windowState = 5, 37
	b.Inventory = NewInventoryTracker()
	b.Inventory.Apply("window_items", map[string]any{"windowId": uint8(5), "stateId": int32(37), "items": []any{nil}})
	if _, _, _, _, ok := b.Inventory.Window(5); !ok {
		t.Fatal("夹具未建立窗口")
	}
	b.Entities = NewEntityTrackerForVersion(763)
	b.Entities.HandlePacket("spawn_entity", map[string]any{"entityId": int32(91), "type": int32(4), "x": 1.0, "y": 2.0, "z": 3.0})
	if _, ok := b.Entities.Get(91); !ok {
		t.Fatal("夹具未建立实体")
	}
	b.observeState("respawn", []byte{1})
	if _, ok := b.Entities.Get(91); ok {
		t.Fatal("旧实体仍可见")
	}
	if _, _, _, _, ok := b.Inventory.Window(5); ok || b.WindowID() != 0 || b.State().Ready {
		t.Fatal("旧窗口或位置仍可见")
	}
}

func TestNetworkCallbackPanicIsPrivate(t *testing.T) {
	vc, peer := newPluginTestSession(t, 763, 64)
	const marker = "sensitive-fixture"
	b := &Bot{Protocol: 763, conn: vc, reg: vc.Reg, closed: make(chan struct{}), spawnCh: make(chan struct{}), OnWorldReset: func(string) { panic(marker) }}
	ended := make(chan error, 1)
	go func() { ended <- b.Run() }()
	sendPluginFrame(t, peer, []byte{0x41, 1})
	select {
	case err := <-ended:
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Fatal("收包异常缺失或泄露原始输入")
		}
		select {
		case <-b.Done():
		default:
			t.Fatal("收包异常后仍未关闭")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("收包异常未结束连接")
	}
}
