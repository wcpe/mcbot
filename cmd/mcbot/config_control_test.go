package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type controlProbe struct {
	stubScenarioCaps
	slots   []byte
	stopped bool
	stopAt  int
}

func (p *controlProbe) vanillaOp(op string, args json.RawMessage) (any, error) {
	var a struct {
		Slot byte `json:"slot"`
	}
	if op != "held_item" || json.Unmarshal(args, &a) != nil {
		return nil, errors.New("未预期的动作")
	}
	p.slots = append(p.slots, a.Slot)
	if len(p.slots) == p.stopAt {
		p.stopped = true
	}
	return nil, p.opErr
}

func controlDocument(steps string) string {
	return `{"schemaVersion":1,"server":{"address":"127.0.0.1:25565"},"groups":[{"name":"demo","usernames":["DemoBot"]}],"scenario":{"key":"demo","steps":[` + steps + `]}}`
}

func startControl(t *testing.T, doc string, probe *controlProbe) (*scenarioRunner, *fileExecution) {
	t.Helper()
	plan, problem := parseConfig([]byte(doc), ".json")
	if problem != nil {
		t.Fatal(problem)
	}
	group := &plan.Groups[0]
	e := &fileExecution{group: group, report: &configReport{}, botNumber: 1, options: scenarioRunnerOptions{
		BotID: "test", Generation: 1, Capabilities: probe, Stopped: func() bool { return probe.stopped },
	}}
	r, err := e.runner(&group.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.dispose)
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	return r, e
}

func controlFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/control.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestControlClockAndJoin(t *testing.T) {
	p := &controlProbe{}
	r, e := startControl(t, controlFixture(t), p)
	if len(p.slots) != 0 {
		t.Fatal("未出生就执行了动作")
	}
	p.spawned = true
	for _, tc := range []struct {
		now  int64
		want []byte
	}{
		{1010, []byte{1}},
		{1059, []byte{1}},
		{1060, []byte{1, 3, 4}},
		{1459, []byte{1, 3, 4}},
		{1460, []byte{1, 3, 4, 2, 6, 7}},
		{1485, []byte{1, 3, 4, 2, 6, 7, 6, 7, 8}},
	} {
		r.tick(tc.now)
		if !bytes.Equal(tc.want, p.slots) {
			t.Fatalf("时刻 %d 期望 %v，收到 %v", tc.now, tc.want, p.slots)
		}
	}
	if r.isTerminal() {
		t.Fatal("没有等待尾步")
	}
	r.tick(1985)
	if r.terminalOutcome() != "succeeded" || len(e.report.Branches) != 3 {
		t.Fatal("分支没有正常汇合")
	}
	for i, index := range []int{1, 2, 0} {
		if b := e.report.Branches[i]; b.Status != "succeeded" || b.At != fmt.Sprintf("$.scenario.steps[2].branches[%d]", index) {
			t.Fatalf("汇合顺序错误 %+v", b)
		}
	}
}

func TestControlStopPropagation(t *testing.T) {
	doc := controlDocument(`{"id":"gate","type":"parallel","limit":2,"timeoutMs":100,"branches":[
		[{"id":"delay","type":"wait","durationMs":200},{"id":"late","type":"switch_item","slot":1}],
		[{"id":"delay","type":"wait","durationMs":100},{"id":"same","type":"switch_item","slot":2}],
		[{"id":"queued","type":"switch_item","slot":3}]]},
		{"id":"tail","type":"switch_item","slot":4}`)
	for _, mode := range []string{"timeout", "cancel", "disconnect", "dispose", "first-error"} {
		t.Run(mode, func(t *testing.T) {
			p := &controlProbe{}
			p.spawned = true
			raw := doc
			if mode == "first-error" {
				raw = strings.ReplaceAll(strings.Replace(doc, `"timeoutMs":100`, `"timeoutMs":500`, 1), `"durationMs":200`, `"durationMs":100`)
				p.opErr = errors.New(privateProbe)
			}
			r, e := startControl(t, raw, p)
			want := []string{"cancelled", "cancelled", "skipped"}
			switch mode {
			case "timeout":
				r.tick(1100)
				result, ok := r.completionEvent(1100)
				if !ok || result.ErrorCode != "STEP_TIMEOUT" || e.failureAt != "$.scenario.steps[0]" {
					t.Fatalf("父层超时未定位 %v", result.ErrorCode)
				}
			case "cancel":
				r.cancel("取消", 1050)
			case "disconnect":
				r.connectionEnded("断开", 1050)
			case "dispose":
				r.dispose()
			case "first-error":
				r.tick(1100)
				want[0] = "failed"
				if e.failureAt != "$.scenario.steps[0].branches[0][1]" || r.terminalOutcome() != "failed" {
					t.Fatalf("首个错误位置 %s", e.failureAt)
				}
			}
			r.tick(9999)
			r.dispose()
			r.dispose()
			var got []string
			for _, b := range e.report.Branches {
				got = append(got, b.Status)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("终态 %v，期望 %v", got, want)
			}
			if mode == "first-error" && !bytes.Equal(p.slots, []byte{1}) || mode != "first-error" && len(p.slots) > 0 {
				t.Fatalf("取消后继续发包 %v", p.slots)
			}
		})
	}
}

func TestControlCancelWithinTick(t *testing.T) {
	p := &controlProbe{stopAt: 1}
	p.spawned = true
	r, _ := startControl(t, controlDocument(`{"type":"repeat","id":"twice","count":2,"steps":[
	{"type":"switch_item","id":"first","slot":1},{"type":"switch_item","id":"second","slot":2}]}`), p)
	r.tick(2000)
	if !bytes.Equal(p.slots, []byte{1}) || !r.isTerminal() {
		t.Fatalf("取消后继续执行同拍动作 %v", p.slots)
	}
}

func TestControlLimits(t *testing.T) {
	leaf := `{"id":"a","type":"wait","durationMs":10}`
	rep := func(count int, s string) string {
		return fmt.Sprintf(`{"id":"r","type":"repeat","count":%d,"steps":[%s]}`, count, s)
	}
	par := func(limit int, lists ...string) string {
		return fmt.Sprintf(`{"id":"p","type":"parallel","limit":%d,"branches":[[%s]]}`, limit, strings.Join(lists, "],["))
	}
	deep := leaf
	for range 7 {
		deep = rep(1, deep)
	}
	motion := `{"id":"walk","type":"move_to","x":1,"y":64,"z":3}`
	for _, step := range []string{rep(0, leaf), rep(33, leaf), rep(32, rep(32, leaf)), deep, par(0, leaf, leaf), par(5, leaf, leaf),
		par(2, par(3, leaf, leaf, leaf), par(2, leaf, leaf)), par(2, motion, motion),
		`{"id":"a","type":"if","when":{"var":"missing","equals":true},"then":[` + leaf + `]}`,
		`{"id":"a","type":"if","when":{"spawned":false},"then":[{"id":"q","use":"missing"}]}`,
		`{"id":"a","type":"sequence","timeoutMs":-1,"steps":[` + leaf + `]}`,
		`{"id":"a","type":"repeat","steps":[` + leaf + `]}`,
	} {
		if plan, e := parseConfig([]byte(controlDocument(step)), ".json"); plan != nil || e == nil || !strings.Contains(e.At, "steps[0]") {
			t.Errorf("未拒绝或缺少位置 %s: %v", step, e)
		}
	}
	for _, step := range []string{par(1, motion, motion), rep(32, leaf), par(2, par(2, leaf, leaf), par(2, leaf, leaf))} {
		if _, e := parseConfig([]byte(controlDocument(step)), ".json"); e != nil {
			t.Errorf("误拒合法计划 %v", e)
		}
	}
}

func TestControlWire(t *testing.T) {
	bin := buildIPCTestBinary(t)
	source := controlFixture(t)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Chdir(t.TempDir())
	path := filepath.Join("控制 场景", "demo.json")
	raw := strings.Replace(source, "127.0.0.1:25565", ln.Addr().String(), 1)
	writeScenarioFixture(t, path, raw)
	for _, tc := range []struct {
		value string
		want  []byte
	}{
		{"true", []byte{1, 3, 4, 2, 6, 7, 6, 7, 8}}, {"false", []byte{1, 3, 4, 2, 5, 8}},
	} {
		p := startProcessProbe(t, bin, "run", path, "--set", "enabled="+tc.value, "--json")
		c, reader := acceptConfigClient(t, ln, "DemoBot")
		spawnConfigClient(t, c)
		if slots := observedSlots(t, reader); !bytes.Equal(slots, tc.want) {
			t.Fatalf("实际切槽 %v，期望 %v", slots, tc.want)
		}
		if result := configResult(t, p, 0); len(result.Branches) != 3 || result.Branches[0].At != "$.scenario.steps[2].branches[1]" {
			t.Fatal("缺少实际分支完成顺序")
		}
	}

	// 父层到期时必须断开，等待中的分支、队列和尾部都无权再发包。
	writeScenarioFixture(t, path, strings.NewReplacer(`"timeoutMs": 3000`, `"timeoutMs": 300`, `"durationMs": 450`, `"durationMs": 1500`).Replace(raw))
	p := startProcessProbe(t, bin, "run", path, "--json")
	c, reader := acceptConfigClient(t, ln, "DemoBot")
	spawnConfigClient(t, c)
	if slots := observedSlots(t, reader); !bytes.Equal(slots, []byte{1, 3, 4}) {
		t.Fatalf("超时前后动作错误 %v", slots)
	}
	if result := configResult(t, p, 1); result.Code != "STEP_TIMEOUT" || result.At != "$.scenario.steps[2]" {
		t.Fatalf("父层超时诊断错误 %s %s", result.Code, result.At)
	}

	writeScenarioFixture(t, path, strings.Replace(raw, `"limit": 2`, `"limit": 9`, 1))
	configResult(t, startProcessProbe(t, bin, "run", path, "--json"), 2)
	if err := ln.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := ln.Accept(); err == nil {
		c.Close()
		t.Fatal("无效控制结构发起了连接")
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestControlCountOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entry.json")
	writeScenarioFixture(t, path, controlFixture(t))
	for _, value := range []string{"2", "2.0", "2e0", "+2", "02", "2.000000000000000001", "0", "33", ""} {
		plan, e := loadConfigWithOptions(path, fileOptions{values: map[string]string{"times": value}})
		if value == "2" || value == "2.0" || value == "2e0" {
			if e != nil || plan.Groups[0].controls["choice.0.pairs"].count != 2 {
				t.Errorf("整数覆盖失败 %q %v", value, e)
			}
		} else if e == nil || !strings.HasSuffix(e.At, ".count") {
			t.Errorf("应在重复次数位置拒绝 %q，实际 %v", value, e)
		}
	}
}

func TestControlInSharedYAML(t *testing.T) {
	path := composeFixture(t)
	dir := filepath.Dir(path)
	writeScenarioFixture(t, filepath.Join(dir, "shared", "actions.yaml"), `schemaVersion: 1
library: true
include: [profiles.json]
vars: {times: 2}
fragments:
  - name: shared
    steps:
      - id: rounds
        type: repeat
        count: "{{times}}"
        steps:
          - id: choose
            type: if
            when: {spawned: true}
            then: [{id: pick, type: switch_item, slot: "{{slot}}"}]
            else: [{id: skip, type: wait_spawn, timeoutMs: 100}]
`)
	plan, problem := loadConfig(path)
	if problem != nil {
		t.Fatal(problem)
	}
	for i := range plan.Groups {
		p := &controlProbe{}
		p.spawned = true
		g := &plan.Groups[i]
		exec := fileExecution{group: g, options: scenarioRunnerOptions{Capabilities: p}}
		r, err := exec.runner(&g.Scenario)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.start(1000); err != nil {
			t.Fatal(err)
		}
		p.spawned = false
		r.tick(1025)
		r.tick(1125)
		r.tick(1500)
		r.dispose()
		if r.terminalOutcome() != "failed" || exec.failureAt != "$.scenario.steps[0].use -> $.include[0].fragments[0].steps[0].steps[0].else[0]" {
			t.Fatalf("第二轮未重新判断或未定位子步骤 %s", exec.failureAt)
		}
		if len(p.slots) != 1 || p.slots[0] != []byte{5, 2}[i] {
			t.Fatalf("分组变量作用域或重复分支错误 %v", p.slots)
		}
	}
}

func BenchmarkControlPlan(b *testing.B) {
	raw, err := os.ReadFile("testdata/control.json")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		plan, problem := parseConfig(raw, ".json")
		if problem != nil || len(plan.Groups) != 1 {
			b.Fatalf("场景预检错误 %v", problem)
		}
	}
}
