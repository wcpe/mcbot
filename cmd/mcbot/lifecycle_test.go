package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestResolveBotPhysicsEnabled(t *testing.T) {
	disable := true
	enable := false
	cases := []struct {
		name string
		cfg  jmBotConfig
		want bool
	}{
		{name: "default_idle", cfg: jmBotConfig{}, want: false},
		{name: "idle_case_insensitive", cfg: jmBotConfig{Behavior: " IDLE "}, want: false},
		{name: "follow", cfg: jmBotConfig{Behavior: "follow"}, want: true},
		{name: "scenario_with_idle_behavior", cfg: jmBotConfig{Behavior: "idle", Scenario: json.RawMessage(`{"seed":1}`)}, want: true},
		{name: "null_scenario_falls_back_to_idle", cfg: jmBotConfig{Behavior: "idle", Scenario: json.RawMessage(" null ")}, want: false},
		{name: "explicit_disable_overrides_scenario", cfg: jmBotConfig{Behavior: "follow", Scenario: json.RawMessage(`{"seed":1}`), DisablePhysics: &disable}, want: false},
		{name: "explicit_enable_overrides_idle", cfg: jmBotConfig{Behavior: "idle", DisablePhysics: &enable}, want: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := resolveBotPhysicsEnabled(test.cfg); got != test.want {
				t.Fatalf("resolveBotPhysicsEnabled()=%v want %v", got, test.want)
			}
		})
	}
}

func TestStopGenerationAcceptsNewerGeneration(t *testing.T) {
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	cfg := jmBotConfig{
		ID: "bot", Name: "bot", Host: "127.0.0.1", Port: 1,
		ConnectNotBeforeUnixMs: time.Now().Add(time.Hour).UnixMilli(),
		Version:                "1.20.1", Generation: 1, SessionID: "session",
	}
	if res := rt.createBots([]jmBotConfig{cfg}); len(res) != 1 || !res[0].Accepted {
		t.Fatalf("创建 Bot 失败: %+v", res)
	}

	res := rt.stopGeneration([]string{cfg.ID}, 2)
	if len(res) != 1 || !res[0].Accepted || res[0].ErrorCode != "" {
		t.Fatalf("较高代次停止应被接受: %+v", res)
	}
	if rt.bots[cfg.ID] != nil {
		t.Fatal("停止后 Bot 应被移除")
	}
}

func TestStopGenerationRejectsOlderGeneration(t *testing.T) {
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	cfg := jmBotConfig{
		ID: "bot", Name: "bot", Host: "127.0.0.1", Port: 1,
		ConnectNotBeforeUnixMs: time.Now().Add(time.Hour).UnixMilli(),
		Version:                "1.20.1", Generation: 2, SessionID: "session",
	}
	if res := rt.createBots([]jmBotConfig{cfg}); len(res) != 1 || !res[0].Accepted {
		t.Fatalf("创建 Bot 失败: %+v", res)
	}

	res := rt.stopGeneration([]string{cfg.ID}, 1)
	if len(res) != 1 || res[0].Accepted || res[0].ErrorCode != "STALE_GENERATION" {
		t.Fatalf("较低代次停止应被拒绝: %+v", res)
	}
	if rt.bots[cfg.ID] == nil {
		t.Fatal("被拒绝的停止不得移除 Bot")
	}

	if res := rt.stopGeneration([]string{cfg.ID}, 0); len(res) != 1 || !res[0].Accepted {
		t.Fatalf("无代次停止应被接受: %+v", res)
	}
}

func TestStopGenerationRejectsNegativeGeneration(t *testing.T) {
	rt := newJMRuntime(1, capTestSink{})
	defer rt.shutdown()
	cfg := jmBotConfig{
		ID: "bot", Name: "bot", Host: "127.0.0.1", Port: 1,
		ConnectNotBeforeUnixMs: time.Now().Add(time.Hour).UnixMilli(),
		Version:                "1.20.1", Generation: 1, SessionID: "session",
	}
	if res := rt.createBots([]jmBotConfig{cfg}); len(res) != 1 || !res[0].Accepted {
		t.Fatalf("创建 Bot 失败: %+v", res)
	}

	res := rt.stopGeneration([]string{cfg.ID}, -1)
	if len(res) != 1 || res[0].Accepted || res[0].ErrorCode != "INVALID_GENERATION" {
		t.Fatalf("负代次停止应被拒绝: %+v", res)
	}
	rt.stopBots([]string{cfg.ID})
}
