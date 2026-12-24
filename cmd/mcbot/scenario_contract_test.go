package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func parseScenarioContract(t *testing.T, steps string) (*scenarioPlan, error) {
	t.Helper()
	raw := `{"seed":7,"scenario":{"key":"all","percent":100,"steps":` + steps + `}}`
	return parseScenario(jmBotConfig{Scenario: json.RawMessage(raw)})
}

func TestParseScenarioContractTimeoutDefaultsMatchControlPlane(t *testing.T) {
	plan, err := parseScenarioContract(t, `[
		{"id":"spawn","type":"wait_spawn"},
		{"id":"wait","type":"wait","durationMs":1000},
		{"id":"send","type":"send_command","command":"/join room"},
		{"id":"probe","type":"wait_probe_event","event":"room_joined"},
		{"id":"barrier","type":"barrier","key":"ready","release":{"type":"all"}},
		{"id":"move","type":"move_to_and_wait","pos":{"x":0,"y":64,"z":0},"radius":2},
		{"id":"find","type":"find_entity","selector":{"types":["zombie"],"radius":16}},
		{"id":"attack","type":"attack_until","selector":{"types":["zombie"],"radius":16},"attackIntervalMs":600,"stop":{"durationMs":1000,"damageAtLeast":1}},
		{"id":"roam","type":"roam_in_area","durationMs":1000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}},
		{"id":"respawn","type":"respawn_and_rejoin","entryStepId":"spawn"},
		{"id":"op","type":"bot_op","op":"set_sneaking","args":{"on":true}}
	]`)
	if err != nil {
		t.Fatalf("合法场景不应失败: %v", err)
	}
	wantTimeouts := map[string]int64{
		"spawn":   30000,
		"wait":    3600000,
		"send":    10000,
		"probe":   30000,
		"barrier": 60000,
		"move":    45000,
		"find":    30000,
		"attack":  3600000,
		"roam":    3600000,
		"respawn": 60000,
		"op":      30000,
	}
	for index := range plan.Steps {
		step := &plan.Steps[index]
		if step.TimeoutMS != wantTimeouts[step.ID] {
			t.Errorf("%s 默认 timeoutMs=%d，期望 %d", step.ID, step.TimeoutMS, wantTimeouts[step.ID])
		}
		if step.MaxAttempts != 1 || step.RetryBackoffMS != 0 || step.ResumePolicy != "restart_step" {
			t.Errorf("%s 默认重试字段无效: %+v", step.ID, step)
		}
	}
	if plan.Steps[4].TimeoutPolicy != "fail" {
		t.Fatalf("barrier 默认 timeoutPolicy=%q", plan.Steps[4].TimeoutPolicy)
	}
	if plan.Steps[7].Stop.SuccessPolicy != "any" {
		t.Fatalf("attack 默认 successPolicy=%q", plan.Steps[7].Stop.SuccessPolicy)
	}
	if plan.Steps[8].MaxPathFailures != 3 {
		t.Fatalf("roam 默认 maxPathFailures=%d", plan.Steps[8].MaxPathFailures)
	}
}

func TestParseScenarioContractAcceptsControlPlaneBoundaries(t *testing.T) {
	_, err := parseScenarioContract(t, `[
		{"id":"roam","type":"roam_in_area","durationMs":1,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":0.5},"pauseMs":{"min":0,"max":0},"maxPathFailures":1},
		{"id":"move","type":"move_to_and_wait","pos":{"x":0,"y":64,"z":0},"radius":256},
		{"id":"find","type":"find_entity","selector":{"radius":0.5,"priority":"random"}},
		{"id":"attack-low","type":"attack_until","selector":{"radius":256},"attackIntervalMs":100,"maxPathFailures":100,"stop":{"durationMs":1000,"minDamageEventsPerWindow":1,"evidenceWindowMs":1000}},
		{"id":"attack-high","type":"attack_until","selector":{"radius":0.5},"attackIntervalMs":5000,"stop":{"durationMs":1000,"minClientAttackAttempts":1},"respawn":{"maxAttempts":1000,"retryBackoffMs":300000,"timeoutMs":300000}}
	]`)
	if err != nil {
		t.Fatalf("控制面边界值应被接受: %v", err)
	}
}

func TestParseScenarioContractRejectsInvalidActions(t *testing.T) {
	longCommand := strings.Repeat("a", 257)
	longRegex := strings.Repeat("a", 129)
	thirtyThreeTypes := make([]string, 33)
	for index := range thirtyThreeTypes {
		thirtyThreeTypes[index] = "zombie"
	}
	typesJSON, err := json.Marshal(thirtyThreeTypes)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		steps string
	}{
		{"timeout 低于下限", `[{"id":"wait","type":"wait","durationMs":1,"timeoutMs":99}]`},
		{"timeout 高于上限", `[{"id":"wait","type":"wait","durationMs":1,"timeoutMs":3600001}]`},
		{"maxAttempts 超上限", `[{"id":"wait","type":"wait","durationMs":1,"maxAttempts":11}]`},
		{"retryBackoff 超上限", `[{"id":"wait","type":"wait","durationMs":1,"retryBackoffMs":60001}]`},
		{"resumePolicy 非法", `[{"id":"wait","type":"wait","durationMs":1,"resumePolicy":"bad"}]`},
		{"wait duration 为 0", `[{"id":"wait","type":"wait","durationMs":0}]`},
		{"空命令", `[{"id":"send","type":"send_command","command":""}]`},
		{"命令含换行", `[{"id":"send","type":"send_command","command":"/say a\nb"}]`},
		{"命令过长", `[{"id":"send","type":"send_command","command":"` + longCommand + `"}]`},
		{"探针事件空白", `[{"id":"probe","type":"wait_probe_event","event":"   "}]`},
		{"barrier key 非法", `[{"id":"barrier","type":"barrier","key":"Bad","release":{"type":"all"}}]`},
		{"barrier all 带非零值", `[{"id":"barrier","type":"barrier","key":"ready","release":{"type":"all","value":1}}]`},
		{"barrier count 缺值", `[{"id":"barrier","type":"barrier","key":"ready","release":{"type":"count"}}]`},
		{"barrier percent 超限", `[{"id":"barrier","type":"barrier","key":"ready","release":{"type":"percent","value":101}}]`},
		{"barrier timeoutPolicy 非法", `[{"id":"barrier","type":"barrier","key":"ready","release":{"type":"all"},"timeoutPolicy":"bad"}]`},
		{"roam radius 过小", `[{"id":"roam","type":"roam_in_area","durationMs":1,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":0.4}}]`},
		{"roam radius 过大", `[{"id":"roam","type":"roam_in_area","durationMs":1,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":257}}]`},
		{"roam pause 反向", `[{"id":"roam","type":"roam_in_area","durationMs":1,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2},"pauseMs":{"min":10,"max":1}}]`},
		{"roam maxPathFailures 超限", `[{"id":"roam","type":"roam_in_area","durationMs":1,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2},"maxPathFailures":101}]`},
		{"move radius 过小", `[{"id":"move","type":"move_to_and_wait","pos":{"x":0,"y":64,"z":0},"radius":0.4}]`},
		{"move 缺 pos", `[{"id":"move","type":"move_to_and_wait","radius":2}]`},
		{"move 探针缺 areaId", `[{"id":"move","type":"move_to_and_wait","pos":{"x":0,"y":64,"z":0},"radius":2,"requireProbeEvent":"area_arrived"}]`},
		{"selector 缺 radius", `[{"id":"find","type":"find_entity","selector":{"types":["zombie"]}}]`},
		{"selector radius 过大", `[{"id":"find","type":"find_entity","selector":{"radius":257}}]`},
		{"selector types 过多", `[{"id":"find","type":"find_entity","selector":{"radius":16,"types":` + string(typesJSON) + `}}]`},
		{"selector nameRegex 过长", `[{"id":"find","type":"find_entity","selector":{"radius":16,"nameRegex":"` + longRegex + `"}}]`},
		{"selector nameRegex 非法", `[{"id":"find","type":"find_entity","selector":{"radius":16,"nameRegex":"["}}]`},
		{"selector priority 非法", `[{"id":"find","type":"find_entity","selector":{"radius":16,"priority":"far"}}]`},
		{"attack interval 过小", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":99,"stop":{"durationMs":1000,"damageAtLeast":1}}]`},
		{"attack interval 过大", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":5001,"stop":{"durationMs":1000,"damageAtLeast":1}}]`},
		{"attack 无可信条件", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"stop":{"durationMs":1000}}]`},
		{"attack evidenceWindow 过小", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"stop":{"durationMs":1000,"minDamageEventsPerWindow":1,"evidenceWindowMs":999}}]`},
		{"attack duration 未覆盖窗口", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"stop":{"durationMs":999,"minDamageEventsPerWindow":1,"evidenceWindowMs":1000}}]`},
		{"attack successPolicy 非法", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"stop":{"durationMs":1000,"damageAtLeast":1,"successPolicy":"best"}}]`},
		{"attack target timeout 为负", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"targetNotFoundTimeoutMs":-1,"stop":{"durationMs":1000,"damageAtLeast":1}}]`},
		{"attack maxPathFailures 超限", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"maxPathFailures":101,"stop":{"durationMs":1000,"damageAtLeast":1}}]`},
		{"attack respawn 缺 timeout", `[{"id":"attack","type":"attack_until","selector":{"radius":16},"attackIntervalMs":600,"stop":{"durationMs":1000,"damageAtLeast":1},"respawn":{"maxAttempts":1}}]`},
		{"respawn entryStepId 非法", `[{"id":"entry","type":"wait","durationMs":1},{"id":"respawn","type":"respawn_and_rejoin","entryStepId":"Bad"}]`},
		{"respawn 入口不存在", `[{"id":"respawn","type":"respawn_and_rejoin","entryStepId":"missing"}]`},
		{"respawn 循环引用", `[{"id":"a","type":"respawn_and_rejoin","entryStepId":"b"},{"id":"b","type":"respawn_and_rejoin","entryStepId":"a"}]`},
		{"bot_op 缺 op", `[{"id":"op","type":"bot_op"}]`},
		{"bot_op op 非法", `[{"id":"op","type":"bot_op","op":"Bad Op"}]`},
		{"bot_op args 非对象", `[{"id":"op","type":"bot_op","op":"send","args":[1,2]}]`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseScenarioContract(t, test.steps); err == nil {
				t.Fatal("非法场景应被拒绝")
			}
		})
	}
}
