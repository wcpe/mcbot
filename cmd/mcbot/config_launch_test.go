package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func launchDocument(groups, steps string, concurrent int) string {
	return fmt.Sprintf(`{"schemaVersion":1,"server":{"address":"127.0.0.1:25565"},"run":{"timeoutMs":12000,"maxConcurrent":%d},"groups":[%s],"scenario":{"key":"group","steps":[%s]}}`, concurrent, groups, steps)
}

const groupGate = `{"id":"together","type":"barrier","key":"ready","release":{"type":"all"},"timeoutMs":3000}`
const groupPick = `{"id":"pick","type":"switch_item","slot":2}`

func requireLaunchPlan(t *testing.T, doc string) *filePlan {
	t.Helper()
	plan, problem := parseConfig([]byte(doc), ".json")
	if problem != nil {
		t.Fatal(problem)
	}
	return plan
}

func TestGroupLaunchStablePlan(t *testing.T) {
	plan, e := loadConfig("testdata/groups.yaml")
	if e != nil {
		t.Fatal(e)
	}
	if plan.MaxConcurrent != 4 || !slices.Equal(plan.Groups[0].Usernames, []string{"red_1", "red_2"}) || len(plan.Schedule) != 4 {
		t.Fatal("模板、并发或计划人数错误")
	}
	for i, slot := range plan.Schedule {
		if slot.OffsetMS != []int64{0, 300, 900, 2000}[i] || slot.Group != i%2 || slot.Batch != i/2 {
			t.Fatalf("组间错峰不符 %+v", slot)
		}
	}
	groups := `{"name":"a","usernameTemplate":"Player{{index}}","count":8,"seed":91,"startIndex":0,"batchSize":3,"batchIntervalMs":200,"startDelayMs":20}`
	input := launchDocument(groups, groupPick, 4)
	a, b := requireLaunchPlan(t, input), requireLaunchPlan(t, input)
	if !reflect.DeepEqual(a, b) || slices.Equal(a.Schedule, requireLaunchPlan(t, strings.Replace(input, "91", "92", 1)).Schedule) {
		t.Fatal("种子没有稳定决定调度顺序")
	}
	seen := map[int]bool{}
	for i, slot := range a.Schedule {
		if slot.Batch != i/3 || slot.OffsetMS != 20+int64(i/3)*200 || seen[slot.Bot] || slot.Bot != slot.Member+1 || a.Groups[0].Usernames[slot.Member] != fmt.Sprintf("Player%d", slot.Member) {
			t.Fatalf("成员映射错误 %+v", slot)
		}
		seen[slot.Bot] = true
	}
	raw, _ := json.Marshal(a.Schedule)
	if strings.Contains(string(raw), "Player") {
		t.Fatal("输出泄露身份")
	}
	old := requireLaunchPlan(t, configSample(t, ".json"))
	if old.MaxConcurrent != 1 || !slices.Equal(old.Schedule, []launchSlot{{Bot: 1}}) {
		t.Fatal("旧版默认串行行为变化")
	}
}

func TestGroupLaunchPreflight(t *testing.T) {
	base := `{"name":"a","usernameTemplate":"Bot{{index}}","count":2}`
	for _, tc := range []struct {
		groups      string
		concurrency int
		steps       string
	}{
		{base, 1, groupGate},
		{base, 0, groupPick},
		{base, 65, groupPick},
		{base + `,{"name":"b","usernames":["bOT2"]}`, 2, groupPick},
		{base + `,{"name":"b","usernameTemplate":"Bee{{index}}","count":63}`, 2, groupPick},
		{`{"name":"a","count":2}`, 2, groupPick},
		{`{"name":"a","usernames":["A"],"count":1,"usernameTemplate":"Bot{{index}}"}`, 2, groupPick},
		{`{"name":"a","count":2,"usernameTemplate":"abcdefghijklmnop{{index}}"}`, 2, groupPick},
		{`{"name":"a","count":2,"usernameTemplate":"A{{unknown}}_{{index}}"}`, 2, groupPick},
		{`{"name":"a","usernames":["A","B"],"batchSize":1,"batchIntervalMs":12000}`, 2, groupPick},
		{`{"name":"a","usernames":["A"],"startDelayMs":12000}`, 2, groupPick},
		{`{"name":"a","usernames":["A"],"reconnectAttempts":4}`, 2, groupPick},
		{`{"name":"a","usernames":["A"],"batchSize":0}`, 2, groupPick},
		{base, 2, strings.Replace(groupGate, `"all"`, `"count","value":3`, 1)},
		{base, 2, strings.Replace(groupGate, `"all"`, `"percent","value":101`, 1)},
		{base, 2, strings.Replace(groupGate, `"all"`, `"percent","value":0`, 1)},
		{base, 2, strings.Replace(groupGate, `"all"`, `"all","value":1`, 1)},
		{base, 2, strings.Replace(groupGate, `"all"`, `"count","value":"{{unknown}}"`, 1)},
	} {
		if p, e := parseConfig([]byte(launchDocument(tc.groups, tc.steps, tc.concurrency)), ".json"); p != nil || e == nil || e.At == "" {
			t.Errorf("无效计划通过预检 %s %s", tc.groups, tc.steps)
		}
	}
}

func TestFileBarrierThresholds(t *testing.T) {
	groups := `{"name":"a","usernameTemplate":"Bot{{index}}","count":3,"vars":{"n":34}}`
	for _, tc := range []struct {
		policy   string
		required int
	}{
		{`"all"`, 3}, {`"count","value":2`, 2}, {`"percent","value":1`, 1}, {`"percent","value":"{{n}}"`, 2}, {`"percent","value":67`, 3},
	} {
		p := requireLaunchPlan(t, launchDocument(groups, strings.Replace(groupGate, `"all"`, tc.policy, 1), 3))
		if got := p.Groups[0].barriers["together"]; got != tc.required {
			t.Errorf("策略 %s 要求 %d 人，实际 %d", tc.policy, tc.required, got)
		}
	}
}

func TestGroupLaunchInterleavedCapacity(t *testing.T) {
	groups := `{"name":"a","usernames":["A","B"],"batchIntervalMs":200},
	{"name":"b","usernames":["C","D"],"startDelayMs":100,"batchIntervalMs":200}`
	steps := `{"id":"outer","type":"repeat","count":2,"steps":[` + groupGate + `]}`
	if p, e := parseConfig([]byte(launchDocument(groups, steps, 2)), ".json"); p != nil || e == nil || e.At != "$.run.maxConcurrent" {
		t.Fatalf("未预检交错批次占满名额 %v", e)
	}
	requireLaunchPlan(t, launchDocument(groups, steps, 3))
	requireLaunchPlan(t, launchDocument(strings.Replace(groups, "100", "500", 1), steps, 2))
}

func TestFileBarrierGenerationAndDeadline(t *testing.T) {
	g := newGroupBarriers(2)
	first := barrierRoundID{"ready", "gate", "/0"}
	second := barrierRoundID{"ready", "gate", "/1"}
	sibling := barrierRoundID{"ready", "other", "/0"}
	disconnected := make(chan struct{})
	a, b := g.join(0, 1, disconnected), g.join(1, 1, nil)
	check := func(s *fileSession, id barrierRoundID, now int64, want barrierState) {
		t.Helper()
		got, _ := g.arrive(s, id, 2, now, now+200)
		if got != want {
			t.Fatalf("轮次 %v 成员 %d 时刻 %d 期望 %d，实际 %d", id, s.member, now, want, got)
		}
	}
	check(a, first, 1000, barrierWaiting)
	check(a, first, 1010, barrierWaiting)
	close(disconnected)
	check(b, first, 1030, barrierWaiting)
	rejoin := g.join(0, 2, nil)
	check(rejoin, second, 1050, barrierWaiting)
	check(b, sibling, 1050, barrierWaiting)
	check(rejoin, first, 1060, barrierReleased)
	check(a, first, 1060, barrierDeparted)
	a.leave()
	g.withdraw(a, second)
	check(b, second, 1090, barrierReleased)
	check(rejoin, sibling, 1251, barrierExpired)
	// 退出后再加入不得重置倒计时，缺席成员也不改变分母。
	key := barrierRoundID{"ready", "gate", "/2"}
	check(rejoin, key, 2000, barrierWaiting)
	rejoin.leave()
	check(g.join(0, 3, nil), key, 2199, barrierWaiting)
	check(b, key, 2200, barrierExpired)
}

func TestFileBarrierRepeatIsolation(t *testing.T) {
	doc := launchDocument(`{"name":"g","usernames":["A","B"]}`, `{"type":"repeat","id":"r","count":2,"steps":[`+groupGate+","+groupPick+`]}`, 2)
	p := requireLaunchPlan(t, doc)
	g := newGroupBarriers(2)
	var runners []*scenarioRunner
	var peers [2]controlProbe
	for i := range peers {
		peers[i].spawned = true
		exec := &fileExecution{group: &p.Groups[0], session: g.join(i, 1, nil), options: scenarioRunnerOptions{Capabilities: &peers[i]}}
		r, err := exec.runner(&p.Groups[0].Scenario)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.dispose)
		runners = append(runners, r)
		if err := r.start(1000); err != nil {
			t.Fatal(err)
		}
		if i == 0 && len(peers[0].slots) != 0 {
			t.Fatal("单个成员提前放行")
		}
	}
	runners[1].tick(1025)
	runners[1].tick(1050)
	if len(peers[1].slots) != 1 || len(peers[0].slots) != 0 {
		t.Fatal("第二轮借用了第一轮的到达记录")
	}
	runners[0].tick(1075)
	runners[1].tick(1100)
	for i, r := range runners {
		if r.terminalOutcome() != "succeeded" || !slices.Equal(peers[i].slots, []byte{2, 2}) {
			t.Fatalf("第 %d 名未完成两轮 %v", i, peers[i].slots)
		}
	}
}

// 释放由最后一名到达者决定。其他成员可能在下一次 tick 之前就断开。
func TestFileBarrierReleaseBeforeNextTick(t *testing.T) {
	doc := launchDocument(`{"name":"a","usernames":["A","B"]}`, groupGate+","+groupPick, 2)
	plan := requireLaunchPlan(t, doc)
	g := newGroupBarriers(2)
	first := g.join(0, 1, nil)
	second := g.join(1, 1, nil)
	probe := &controlProbe{}
	probe.spawned = true
	start := func(s *fileSession) *scenarioRunner {
		t.Helper()
		exec := fileExecution{group: &plan.Groups[0], session: s, options: scenarioRunnerOptions{Capabilities: probe}}
		r, err := exec.runner(&plan.Groups[0].Scenario)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.dispose)
		if err := r.start(1000); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := start(first)
	if first.committed.Load() {
		t.Fatal("屏障未放行时就禁止重入")
	}
	start(second)
	r.connectionEnded("断线", 1001)
	if !first.committed.Load() || !second.committed.Load() || !slices.Equal(probe.slots, []byte{2}) {
		t.Fatal("组已放行，尚未轮询的成员断开后仍可重跑")
	}
}

func TestFileBarrierEarliestDeadline(t *testing.T) {
	g := newGroupBarriers(3)
	a, b, c := g.join(0, 1, nil), g.join(1, 1, nil), g.join(2, 1, nil)
	key := barrierRoundID{"ready", "gate", ""}
	// 第二名成员更早进入步骤，等到出生才到达。不能等到其下次轮询才检查它的截止时间。
	g.arrive(a, key, 3, 1000, 1200)
	g.arrive(b, key, 3, 1020, 1100)
	if got, _ := g.arrive(c, key, 3, 1110, 1310); got != barrierExpired {
		t.Fatal("已有成员到期，迟到者仍触发放行")
	}
	if got, _ := g.arrive(c, key, 3, 1090, 1310); got != barrierExpired {
		t.Fatal("较早发出的时钟事件重新打开了已超时的屏障")
	}
}
