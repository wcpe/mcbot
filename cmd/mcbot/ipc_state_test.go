package main

import (
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
)

func nextIPCEvent(t *testing.T, c *ipcclient.Client) ipcEvent {
	t.Helper()
	select {
	case event, ok := <-c.Events():
		if !ok {
			t.Fatal("IPC 事件流提前关闭")
		}
		return event
	case <-time.After(8 * time.Second):
		t.Fatal("IPC 事件等待超时")
		return ipcEvent{}
	}
}

func nextIPCStateEvent(t *testing.T, c *ipcclient.Client, name, request string) ipcEvent {
	t.Helper()
	event := nextIPCEvent(t, c)
	if event.Event != name || event.RequestID != request {
		t.Fatalf("等待 %s/%s，收到 %+v", name, request, event)
	}
	return event
}

func TestIPCStateSnapshotAndPositionCorrection(t *testing.T) {
	c, ln := lifecycleClient(t)
	peer := lifecycleDial(t, c, ln, "a", 763, true)
	loginConfigClient(t, peer.Conn)
	lifecycleNext(t, c, "login", "a", 1, 1, 0)
	connected := lifecycleNext(t, c, "connected", "a", 1, 2, 0)

	if err := c.SendCommand(ipcCommand{Cmd: ipcStateCommand, ID: "a", RequestID: "before", Generation: connected.Generation}); err != nil {
		t.Fatal(err)
	}
	before := nextIPCStateEvent(t, c, "state", "before")
	if before.Generation != connected.Generation || before.State == nil || before.State.Status != "not_ready" || before.State.Ready || before.State.Position != nil || before.SpawnRound != 0 || before.State.SpawnRound != 0 {
		t.Fatalf("首次权威位置前的快照错误 %+v", before)
	}

	for _, category := range []string{ipcclient.CategoryPositionCorrection, ipcclient.CategoryState} {
		if err := c.SendCommand(ipcCommand{Cmd: "subscribe", ID: "a", Generation: connected.Generation, RequestID: "sub-" + category, SubscriptionID: category, Category: category}); err != nil {
			t.Fatal(err)
		}
		if event := nextIPCStateEvent(t, c, "subscribed", "sub-"+category); event.Category != category {
			t.Fatalf("订阅类别错误 %+v", event)
		}
	}

	lifecyclePosition(t, peer, 12)
	var spawned bool
	var position, state ipcEvent
	for !spawned || position.Event == "" || state.Event == "" {
		event := nextIPCEvent(t, c)
		switch event.Event {
		case "spawned":
			if event.ID != "a" || event.Generation != 1 || event.Sequence != 3 || event.SpawnRound != 1 {
				t.Fatalf("出生事件边界错误 %+v", event)
			}
			spawned = true
		case "telemetry":
			switch event.Category {
			case ipcclient.CategoryPositionCorrection:
				position = event
			case ipcclient.CategoryState:
				state = event
			default:
				t.Fatalf("首次进入世界收到错误类别 %+v", event)
			}
		default:
			t.Fatalf("首次进入世界收到错误事件 %+v", event)
		}
	}
	if position.Category != ipcclient.CategoryPositionCorrection || position.Position == nil || position.StateSequence == 0 || position.SpawnRound != 1 {
		t.Fatalf("位置校正缺少状态边界 %+v", position)
	}
	if state.Category != ipcclient.CategoryState || state.State == nil || state.State.Status != "ready" || !state.State.Ready || state.State.Position == nil || state.State.StateSequence != position.StateSequence || state.SpawnRound != 1 {
		t.Fatalf("首次权威快照错误 %+v", state)
	}

	if err := c.SendCommand(ipcCommand{Cmd: ipcSnapshotCommand, ID: "a", RequestID: "after", Generation: connected.Generation}); err != nil {
		t.Fatal(err)
	}
	after := nextIPCStateEvent(t, c, "state", "after")
	if after.State == nil || after.State.Status != "ready" || after.State.StateSequence != state.State.StateSequence || after.State.Position == nil || after.SpawnRound != 1 {
		t.Fatalf("查询快照与事件边界不一致 %+v", after)
	}

	lifecycleRespawn(t, peer)
	lifecyclePosition(t, peer, 14)
	var nextPosition, nextState ipcEvent
	var respawned bool
	for !respawned || nextPosition.Event == "" || nextState.Event == "" {
		event := nextIPCEvent(t, c)
		switch event.Event {
		case "respawned":
			if event.ID != "a" || event.Generation != 1 || event.Sequence != 4 || event.SpawnRound != 2 {
				t.Fatalf("重生事件边界错误 %+v", event)
			}
			respawned = true
		case "telemetry":
			switch event.Category {
			case ipcclient.CategoryPositionCorrection:
				nextPosition = event
			case ipcclient.CategoryState:
				if event.State == nil || event.State.Status == "respawning" {
					if event.SpawnRound != 0 || event.State == nil {
						t.Fatalf("重生过渡状态错误 %+v", event)
					}
					continue
				}
				nextState = event
			default:
				t.Fatalf("重生后收到错误类别 %+v", event)
			}
		default:
			t.Fatalf("重生后收到错误事件 %+v", event)
		}
	}
	if nextPosition.SpawnRound != 2 || nextPosition.StateSequence <= position.StateSequence || nextState.State == nil || nextState.State.Status != "ready" || nextState.SpawnRound != 2 {
		t.Fatalf("重生后仍交付旧轮次或序号未前进 position=%+v state=%+v", nextPosition, nextState)
	}

	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	lifecycleNext(t, c, "disconnected", "a", 1, 5, 0)
	lifecycleQuit(t, c)
}
