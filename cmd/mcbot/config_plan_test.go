package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/version"
)

func configSample(t *testing.T, ext string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/scenario" + ext)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func TestFileConfigEquivalentPlans(t *testing.T) {
	y, problem := loadConfig("testdata/scenario.yaml")
	if problem != nil {
		t.Fatal(problem)
	}
	j, problem := loadConfig("testdata/scenario.json")
	if problem != nil || !reflect.DeepEqual(y, j) {
		t.Fatalf("配对计划不一致: %v", problem)
	}
	steps := y.Groups[0].Scenario.Steps
	if y.Protocol != 763 || y.Groups[0].Profile != nil || y.TimeoutMS != 60000 || len(steps) != 3 || steps[0].Type != "wait_spawn" ||
		steps[0].TimeoutMS != 30000 || steps[1].Op != "held_item" || string(steps[1].Args) != `{"slot":2}` ||
		steps[2].DurationMS != 500 || y.Groups[0].Scenario.index["settle"] != 2 {
		t.Fatal("默认值、动作参数或顺序错误")
	}
	minimal := `{"schemaVersion":1,"server":{"address":"127.0.0.1:25565"},"groups":[{"name":"local","usernames":["DemoBot"]}],"scenario":{"key":"demo","steps":[{"type":"wait_spawn","id":"spawn"},{"type":"switch_item","id":"select","slot":2},{"type":"wait","id":"settle","durationMs":500}]}}`
	p, problem := parseConfig([]byte(minimal), ".json")
	if problem != nil || !reflect.DeepEqual(p, y) {
		t.Fatalf("缺省值与显式配置不一致: %v", problem)
	}
	legacy, err := parseScenario(jmBotConfig{Scenario: json.RawMessage(`{"scenario":{"key":"demo","steps":[{"type":"wait","id":"settle","durationMs":500}]},"seed":42}`)})
	if err != nil || legacy.Seed != 42 || !reflect.DeepEqual(legacy.Steps[0], steps[2]) {
		t.Fatalf("旧 Worker 场景不兼容: %v", err)
	}
}

func TestFileConfigSchemaParity(t *testing.T) {
	schema, err := configSchema()
	if err != nil {
		t.Fatal(err)
	}
	base := configSample(t, ".json")
	for _, tc := range []struct {
		from, to string
		ok       bool
	}{
		{"763", "767", true},
		{"763", `"1.21.11"`, true},
		{"763", "999", false},
		{"763", "null", false},
		{`"schemaVersion": 1`, `"schemaVersion": 2`, false},
		{`"slot": 2`, `"slot": 8`, true},
		{`"slot": 2`, `"slot": 9`, false},
		{`"slot": 2`, `"slot": "2"`, false},
		{`"slot": 2`, `"slot": 1, "futureSecret":"fixture-private"`, false},
		{`"slot": 2`, `"slot": 1, "fixture-private":true`, false},
		{`"slot": 2`, `"hand": 1`, false},
		{`"switch_item", "slot": 2`, `"send_command", "command":"fixture-private"`, false},
		{`"switch_item", "slot": 2`, `"send_command", "command":"/list players"`, true},
		{`"switch_item", "slot": 2`, `"send_command", "command":"/ list"`, false},
		{`"switch_item", "slot": 2`, `"send_command", "command":"/list\nnext"`, false},
		{`"switch_item", "slot": 2`, `"send_command", "command":"/list\rnext"`, false},
		{`"switch_item", "slot": 2`, `"send_command", "command":"/list\u0000next"`, false},
		{`"slot": 2`, `"slot": 2, "hand": 1`, false},
		{`"durationMs": 500`, `"durationMs": -1`, false},
		{`"durationMs": 500`, `"durationMs": 0`, false},
		{`"timeoutMs": 60000`, `"timeoutMs": 99`, false},
		{`"loader": "vanilla"`, `"loader":"forge","mods":["example"],"channels":["demo:events"]`, true},
		{`"loader": "vanilla"`, `"loader":"vanilla","mods":["example"]`, false},
		{`"loader": "vanilla"`, `"loader":"forge","mods":["invalid!"]`, false},
		{`"run":`, `"futureSecret":`, false},
	} {
		raw := strings.Replace(base, tc.from, tc.to, 1)
		var value any
		if raw == base || json.Unmarshal([]byte(raw), &value) != nil {
			t.Fatal("无效测试输入")
		}
		_, problem := parseConfig([]byte(raw), ".json")
		if (schema.Validate(value) == nil) != tc.ok || (problem == nil) != tc.ok || problem != nil && (problem.At == "" || strings.Contains(problem.Error(), "fixture-private")) {
			t.Errorf("Schema 或加载器不符 %s: %v", tc.to, problem)
		}
	}
	var def struct {
		Properties struct {
			Server struct {
				Properties struct {
					Protocol struct{ AnyOf []struct{ Enum []any } }
				}
			}
		}
	}
	if err := json.Unmarshal(configSchemaJSON, &def); err != nil {
		t.Fatal(err)
	}
	if len(def.Properties.Server.Properties.Protocol.AnyOf) == 0 {
		t.Fatal("协议选择项缺失")
	}
	for _, v := range def.Properties.Server.Properties.Protocol.AnyOf[0].Enum {
		if _, ok := version.Resolve(fmt.Sprint(v)); !ok {
			t.Errorf("Schema 多报协议 %v", v)
		}
	}
	for _, id := range data.Versions {
		for _, v := range []any{id, data.GameVersion[id]} {
			protocol, _ := json.Marshal(v)
			p, err := parseConfig([]byte(strings.Replace(base, "763", string(protocol), 1)), ".json")
			if err != nil || p.Protocol != id {
				t.Fatalf("协议 %d 预检错误: %v", id, err)
			}
		}
	}
}

func TestFileConfigActions(t *testing.T) {
	base := configSample(t, ".json")
	for _, step := range []string{
		`"switch_item", "slot": 0`, `"use_item", "hand": 1`, `"swing"`, `"respawn"`, `"close_window"`,
		`"look", "yaw": 90, "pitch": 0`, `"move", "x": 0, "y": 64, "z": 4`,
		`"look_move", "x": 1, "y": 64, "z": 2, "yaw": 0, "pitch": 1`,
		`"move_to", "x": 0, "y": 64, "z": 0`, `"attack", "entityId": 1`,
		`"interact_entity", "entityId": 2`, `"send_command", "command": "/list"`,
	} {
		raw := strings.Replace(base, `"switch_item", "slot": 2`, step, 1)
		p, problem := parseConfig([]byte(raw), ".json")
		if problem != nil {
			t.Errorf("%s: %v", step, problem)
			continue
		}
		s := p.Groups[0].Scenario.Steps[1]
		if s.Type == "bot_op" && (s.Op == "" || bytes.Contains(s.Args, []byte(`"action"`))) {
			t.Errorf("操作名与参数未分离: %s", step)
		}
	}
}

func TestFileConfigRefusesInvalidInput(t *testing.T) {
	y, j := configSample(t, ".yaml"), configSample(t, ".json")
	for _, tc := range []struct{ ext, raw, where string }{
		{".json", strings.Replace(j, `"slot": 2`, `"slot": 2, "\u0073lot": 1`, 1), "byte"},
		{".json", j + j, "byte"},
		{".json", y, "byte"},
		{".json", strings.Replace(j, ":25565", ":99999", 1), "server.address"},
		{".json", strings.Replace(j, "settle", "spawn", 1), "steps[2]"},
		{".yaml", strings.Replace(y, "slot: 2", "slot: 2\n      slot: 3", 1), "line"},
		{".yml", strings.Replace(y, "slot: 2", "slot: null", 1), "steps[1]"},
		{".yaml", strings.Replace(y, "slot: 2", "slot: 9", 1), "steps[1]"},
		{".yaml", strings.Replace(y, "durationMs: 500", "durationMs: 500\n      timeoutMs: 200", 1), "durationMs"},
		{".yaml", strings.Replace(y, "durationMs: 500", "durationMs: 2s", 1), "steps[2]"},
		{".yaml", strings.Replace(y, "1.20.1", "fixture-private", 1), "server.protocol"},
		{".yaml", strings.Replace(y, "DemoBot", "DemoBot, demobot", 1), "groups[0]"},
		{".yaml", strings.Replace(y, "slot: 2", "slot: &secret 2", 1), "line"},
		{".yaml", y + "\n---\n" + y, "$"},
		{".yaml", y + "\nextra: fixture-private", "line"},
		{".json", strings.Replace(j, `"run":`, `"fixture-private":`, 1), "byte"},
		{".yaml", y + "\ninvalid: [fixture-private", "$"},
		{".yaml", string(bytes.Repeat([]byte{'a'}, maxConfigSize+1)), "$"},
		{".yaml", string([]byte{255}), "$"},
		{".cfg", y, "$"},
	} {
		p, err := parseConfig([]byte(tc.raw), tc.ext)
		if p != nil || err == nil || !strings.Contains(err.At, tc.where) || strings.Contains(err.Error(), "fixture-private") {
			t.Errorf("应在 %s 拒绝 %s: %v", tc.where, tc.ext, err)
		}
	}
}

func TestFileConfigExactNumbers(t *testing.T) {
	for _, ext := range []string{".json", ".yaml"} {
		base := configSample(t, ext)
		for _, number := range []string{"60000.000000000001", "100.00000000000000001", "1e-9999"} {
			raw := strings.Replace(base, "60000", number, 1)
			if _, problem := parseConfig([]byte(raw), ext); problem == nil || problem.Code != "CONFIG_INVALID" {
				t.Errorf("%s 非整数超时被接受: %s", ext, number)
			}
		}
		for _, number := range []string{"1000.0", "1e3"} {
			raw := strings.Replace(base, "60000", number, 1)
			if plan, problem := parseConfig([]byte(raw), ext); problem != nil || plan.TimeoutMS != 1000 {
				t.Errorf("%s 整数超时解析错误: %s %v", ext, number, problem)
			}
		}
	}
}

func TestFileConfigOffline(t *testing.T) {
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, ext := range []string{".yaml", ".json"} {
		raw := strings.Replace(configSample(t, ext), "127.0.0.1:25565", l.Addr().String(), 1)
		if _, problem := parseConfig([]byte(raw), ext); problem != nil {
			t.Fatal(problem)
		}
	}
	if err := l.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := l.Accept(); err == nil {
		c.Close()
		t.Fatal("校验连接了服务端")
	} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatal(err)
	}
}

func TestEntityInteractionHandInPlan(t *testing.T) {
	op := operation{Action: "interact_entity", Entity: 7, Hand: 1}
	if req, ok := op.actionRequest(); !ok || req.Hand != 1 {
		t.Error("脚本丢失副手参数")
	}
	raw := strings.Replace(configSample(t, ".json"), `"switch_item", "slot": 2`, `"interact_entity", "entityId":7,"hand":1`, 1)
	plan, err := parseConfig([]byte(raw), ".json")
	if err != nil {
		t.Fatal(err)
	}
	step := plan.Groups[0].Scenario.Steps[1]
	if !bytes.Contains(step.Args, []byte(`"hand":1`)) {
		t.Fatalf("场景丢失副手参数 %s", step.Args)
	}
}
