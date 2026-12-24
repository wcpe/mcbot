package main

import (
	"encoding/json"
	"fmt"
)

func (s *jsonSink) Action(e actionEvent) { s.emit(map[string]any{"evt": "action-event", "action": e}) }
func (s *jsonSink) Progress(e scriptProgress) {
	s.emit(struct {
		Evt string `json:"evt"`
		scriptProgress
	}{"script-progress", e})
}
func (s *jsonSink) Scheduled(e scheduleResult) {
	s.emit(struct {
		Evt string `json:"evt"`
		scheduleResult
	}{"command-schedule-result", e})
}

// jsonEventSink handleJSON 的最小事件出口：jsonSink 与测试替身均可实现。
type jsonEventSink interface {
	BotEvent(botID, typ string, data map[string]any)
	emit(v any)
}

func (rt *jmRuntime) handleJSON(sink jsonEventSink, cmd string, raw json.RawMessage) error {
	var c struct {
		RequestID string          `json:"requestId"`
		BotID     string          `json:"botId"`
		Behavior  string          `json:"behavior"`
		Target    string          `json:"target"`
		Config    json.RawMessage `json:"config"`
		ScriptID  string          `json:"scriptId"`
		BotIDs    []string        `json:"botIds"`
		Steps     []operation     `json:"steps"`
		Signals   []actionSignal  `json:"signals"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return err
	}
	switch cmd {
	case "set-behavior":
		if err := rt.setBehavior(c.BotID, c.Behavior, c.Target, c.Config); err != nil {
			rt.emitBotErrorFor(err, c.BotID)
			return nil
		}
		sink.BotEvent(c.BotID, "behavior-changed", map[string]any{"behavior": c.Behavior, "target": c.Target})
	case "run-script":
		if err := rt.runScript(c.ScriptID, c.BotIDs, c.Steps); err != nil {
			rt.emitBotErrorFor(err, "")
			return nil
		}
		return nil
	case "stop-script":
		if err := rt.stopScript(c.ScriptID); err != nil {
			rt.emitBotErrorFor(err, "")
			return nil
		}
		return nil
	case "signal-actions":
		receipts := rt.signalBatch(c.Signals)
		sink.emit(map[string]any{"evt": "signal-result", "requestId": c.RequestID, "signalResults": receipts})
	case "command-schedule", "command-schedule-release", "command-schedule-cancel":
		var req scheduleRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		evt := cmd + "-result"
		if cmd == "command-schedule" {
			evt = "command-schedule-accepted"
		}
		sink.emit(struct {
			Evt       string `json:"evt"`
			RequestID string `json:"requestId"`
			scheduleReceipt
		}{evt, c.RequestID, rt.schedule(cmd, req)})
	default:
		return fmt.Errorf("未知编排命令 %q", cmd)
	}
	return nil
}
