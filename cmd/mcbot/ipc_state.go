package main

import (
	"github.com/wcpe/mcbot/bot"
)

const (
	ipcStateCommand    = "state"
	ipcSnapshotCommand = "snapshot"
)

func isStateSnapshotCommand(command string) bool {
	return command == ipcStateCommand || command == ipcSnapshotCommand
}

func (p *processControl) stateSnapshot(c ipcCommand, x *ipcBot) ipcEvent {
	ev := ipcEvent{Event: "action_error", ID: c.ID, RequestID: c.RequestID}
	if x == nil {
		ev.ErrorCode, ev.Error = bot.ActionErrorNotConnected, "机器人未连接"
		return ev
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	ev.Generation = x.generation
	if x.endingLocked() {
		ev.ErrorCode, ev.Error = bot.ActionErrorNotConnected, "机器人未连接"
		return ev
	}
	if c.Generation != 0 && c.Generation != x.generation {
		ev.ErrorCode, ev.Error = "ipc_generation_mismatch", "查询操作的连接代次已失效"
		return ev
	}
	snapshot := stateSnapshot(x.b.State())
	ev.Event = "state"
	ev.SpawnRound = snapshot.SpawnRound
	ev.StateSequence = snapshot.StateSequence
	ev.State = &snapshot
	return ev
}
