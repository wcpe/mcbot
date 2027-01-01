package main

import (
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

// 只跨连接恢复显式订阅，不得继承物品和修订号。旧代次的退订不能删除新订阅。
func TestInventorySubscriptionAcrossReconnect(t *testing.T) {
	c, ln := lifecycleClient(t)
	peer := messageConnect(t, c, ln, "a", 763, 1)
	lifecyclePosition(t, peer, 1)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	messageSend(t, c, ipcCommand{Cmd: "subscribe", ID: "a", RequestID: "watch", Generation: 1, SubscriptionID: "items", Category: "inventory", Restore: true})
	messageNext(t, c, "subscribed", "a")
	lifecycleWrite(t, peer, []byte{0x12, 0, 2, 2, 1, 0xac, 2, 7, 0, 0, 0})
	before := messageNext(t, c, "inventory", "a")
	if before.Inventory == nil || before.Inventory.Slots[0].Item.Count != 7 || before.Generation != 1 {
		t.Fatal("未收到旧代物品")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", RequestID: "leave", Generation: 1, Reconnect: &ipcclient.ReconnectPolicy{DelayMS: 100, MaxAttempts: 1}})
	lifecycleNext(t, c, "disconnected", "a", 1, 4, 0)
	retryEvent(t, c, "waiting", "leave", 1, 1)
	retryEvent(t, c, "connecting", "leave", 2, 1)
	conn, r := acceptConfigClient(t, ln, "Probea")
	loginConfigClient(t, conn)
	lifecycleNext(t, c, "login", "a", 2, 1, 0)
	lifecycleNext(t, c, "connected", "a", 2, 2, 0)
	next := &batchPeer{Conn: conn, r: r}
	lifecyclePosition(t, next, 2)
	lifecycleNext(t, c, "spawned", "a", 2, 3, 1)
	retryEvent(t, c, "completed", "leave", 2, 1)
	messageSend(t, c, ipcCommand{Cmd: "inventory", ID: "a", RequestID: "check", Generation: 2})
	fresh := messageNext(t, c, "inventory", "a")
	if fresh.Inventory == nil || fresh.Inventory.Complete || fresh.Inventory.Slots[0].Item.Status != "unknown" || fresh.Inventory.Cursor.Status != "unknown" {
		t.Fatal("重连沿用了旧代物品")
	}
	messageSend(t, c, ipcCommand{Cmd: "unsubscribe", ID: "a", RequestID: "stale", Generation: 1, SubscriptionID: "items"})
	if ev := messageNext(t, c, "protocol_error", "a"); ev.ErrorCode != "ipc_generation_mismatch" {
		t.Fatal("旧代退订未被拒绝")
	}
	lifecycleWrite(t, next, []byte{0x14, 0, 1, 0, 0, 0})
	ev := messageNext(t, c, "inventory", "a")
	if ev.Generation != 2 || ev.SubscriptionID != "items" || ev.Inventory == nil || ev.Inventory.Revision != 1 || ev.Inventory.Slots[0].Item.Status != "empty" {
		t.Fatal("恢复后未收到新代的第一条槽位更新")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", Generation: 2})
	lifecycleNext(t, c, "disconnected", "a", 2, 4, 0)
	lifecycleQuit(t, c)
}
