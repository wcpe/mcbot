package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/session"
)

const responseQuery = `{"id":"read","type":"wait_response","source":"payload","channel":"demo:reply","request":"/query {{requestId}}","timeoutMs":200,"match":[{"field":"status","equals":"ready"}],"capture":[{"field":"items[0].slot","name":"slot","type":"integer"}]}`
const responsePick = `{"id":"pick","type":"switch_item","slot":"{{slot}}"}`

type responseProbe struct {
	controlProbe
	commands  []string
	onCommand func(string)
}

func (c *responseProbe) chat(command string) error {
	c.commands = append(c.commands, command)
	if c.onCommand != nil {
		c.onCommand(command)
	}
	return nil
}

func responseHarness(t *testing.T, steps string, gen int64) (*fileExecution, *scenarioRunner, *responseProbe) {
	t.Helper()
	plan := requireLaunchPlan(t, controlDocument(steps))
	group := &plan.Groups[0]
	probe := &responseProbe{}
	probe.spawned = true
	e := &fileExecution{group: group, botNumber: 1, report: &configReport{}, inbox: newResponseInbox(gen), options: scenarioRunnerOptions{BotID: "demo", Generation: gen, Capabilities: probe}}
	r, err := e.runner(&group.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.dispose)
	return e, r, probe
}

func deliverResponse(in *responseInbox, gen, now int64, channel, id, slot string) {
	in.publish(gen, responseRoute{"payload", channel}, now, func() (responseEvent, bool) {
		return payloadEvent([]byte(fmt.Sprintf(`{"requestId":%q,"status":"ready","items":[{"slot":%s}]}`, id, slot)))
	})
}

func TestResponseBeforeReceiptAndDuplicate(t *testing.T) {
	e, r, p := responseHarness(t, responseQuery+","+responsePick, 4)
	p.onCommand = func(command string) {
		id := strings.Fields(command)[1]
		// 在发送调用返回之前投递，错误代次、错误通道、错误请求和第二份响应均不得覆盖第一份结果。
		deliverResponse(e.inbox, 3, 1000, "demo:reply", id, "1")
		deliverResponse(e.inbox, 4, 1000, "demo:other", id, "2")
		deliverResponse(e.inbox, 4, 1000, "demo:reply", "stale", "3")
		deliverResponse(e.inbox, 4, 1000, "demo:reply", id, "4")
		deliverResponse(e.inbox, 4, 1000, "demo:reply", id, "5")
	}
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.slots, []byte{4}) || r.terminalOutcome() != "succeeded" || len(e.inbox.waiting) != 0 {
		t.Fatal("早到或重复响应处理错误")
	}
}

func TestResponseTimeoutAndGeneration(t *testing.T) {
	e, r, p := responseHarness(t, responseQuery+","+responsePick, 1)
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	old := strings.Fields(p.commands[0])[1]
	deliverResponse(e.inbox, 1, 1200, "demo:reply", old, "2")
	r.tick(1200)
	completed, ok := r.completionEvent(1200)
	if !ok || completed.ErrorCode != "RESPONSE_TIMEOUT" || len(e.inbox.waiting) > 0 || len(p.slots) > 0 {
		t.Fatalf("响应过期未清理 %s", completed.ErrorCode)
	}
	next, err := e.runner(&e.group.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	defer next.dispose()
	if err := next.start(1300); err != nil {
		t.Fatal(err)
	}
	fresh := strings.Fields(p.commands[1])[1]
	if old == fresh {
		t.Fatal("复用旧关联标识")
	}
	deliverResponse(e.inbox, 1, 1301, "demo:reply", old, "3")
	next.tick(1325)
	if len(p.slots) != 0 {
		t.Fatal("旧轮次响应污染新等待")
	}
	deliverResponse(e.inbox, 1, 1499, "demo:reply", fresh, "6")
	next.tick(1525)
	if !slices.Equal(p.slots, []byte{6}) || next.terminalOutcome() != "succeeded" {
		t.Fatal("截止前到达的响应被下一拍误判为超时")
	}
}

func TestResponseCursorAndCancel(t *testing.T) {
	step := `{"id":"change","type":"wait_response","source":"block_change","match":[{"field":"x","equals":1}],"capture":[{"field":"state","name":"slot","type":"integer"}]}`
	e, r, p := responseHarness(t, step+","+responsePick, 2)
	in := e.inbox
	route := responseRoute{source: "block_change"}
	// 模拟已进入回调但尚未解码完毕的旧事件，登记晚于其游标，不能消费它。
	prior := in.register(&responsePlan{Source: "block_change"}, &scenarioActionContext{Deadline: 3000})
	in.publish(2, route, 1000, func() (responseEvent, bool) {
		if err := r.start(1001); err != nil {
			t.Fatal(err)
		}
		return responseEvent{fields: map[string]responseValue{"x": integerField(1), "state": integerField(1)}}, true
	})
	in.remove(prior)
	r.tick(1050)
	if len(p.slots) != 0 {
		t.Fatal("旧事件越过游标")
	}
	r.cancel("stop", 1060)
	in.publish(2, route, 1070, func() (responseEvent, bool) {
		return responseEvent{fields: map[string]responseValue{"x": integerField(1), "state": integerField(4)}}, true
	})
	r.tick(1100)
	if len(in.waiting) != 0 || len(p.slots) > 0 || r.terminalOutcome() != "cancelled" {
		t.Fatal("取消后仍存在等待或动作")
	}
}

// 将调度时钟推进到截止点时，收包线程已经收到帧，但还没完成字段解码。
func TestResponseDecodeAcrossDeadline(t *testing.T) {
	for _, mode := range []string{"match", "foreign", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			e, r, p := responseHarness(t, responseQuery+","+responsePick, 1)
			if err := r.start(1000); err != nil {
				t.Fatal(err)
			}
			id := strings.Fields(p.commands[0])[1]
			if mode == "foreign" {
				id = "unrelated"
			}
			started, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				e.inbox.publish(1, responseRoute{"payload", "demo:reply"}, 1199, func() (responseEvent, bool) {
					close(started)
					<-resume
					return payloadEvent([]byte(fmt.Sprintf(`{"requestId":%q,"status":"ready","items":[{"slot":4}]}`, id)))
				})
			}()
			<-started
			r.tick(1200)
			if mode == "cancel" {
				r.cancel("取消", 1201)
			}
			close(resume)
			<-done
			// 截止后到达的帧不能趁前一帧尚未被消费而生效。
			deliverResponse(e.inbox, 1, 1202, "demo:reply", strings.Fields(p.commands[0])[1], "7")
			r.tick(1225)
			event, ok := r.completionEvent(1225)
			if !ok || len(e.inbox.waiting) != 0 {
				t.Fatal("等待未收尾")
			}
			switch mode {
			case "match":
				if event.Status != "succeeded" || !slices.Equal(p.slots, []byte{4}) {
					t.Fatalf("截止前到达的响应丢失 %s %v", event.ErrorCode, p.slots)
				}
			case "foreign":
				if event.ErrorCode != "RESPONSE_TIMEOUT" || len(p.slots) > 0 {
					t.Fatal("无关或过期响应生效")
				}
			case "cancel":
				if event.Status != "cancelled" || len(p.slots) > 0 {
					t.Fatal("解码期间的取消未生效")
				}
			}
		})
	}
}

func TestResponsePreflight(t *testing.T) {
	for _, tc := range []struct{ steps, where string }{
		{strings.Replace(responseQuery, "items[0].slot", "items[64].id", 1), "capture[0].field"},
		{strings.Replace(responseQuery, "items[0].slot", "private", 1), "capture[0].field"},
		{strings.Replace(responseQuery, "{{requestId}}", "manual", 1), ".request"},
		{strings.Replace(responseQuery, "demo:reply", "invalid", 1), ".channel"},
		{strings.Replace(responseQuery, `"type":"integer"`, `"type":"integer","default":"2"`, 1), ".default"},
		{strings.Replace(responseQuery, `"type":"integer"`, `"type":"string"`, 1) + "," + responsePick, "steps[1].slot"},
		{responseQuery + `,{"id":"bad","type":"send_command","command":"/{{slot}} x"}`, "steps[1].command"},
		{`{"id":"p","type":"parallel","branches":[[` + responseQuery + `],[` + responseQuery + `]]}`, "branches[1][0].capture[0].name"},
		{`{"id":"p","type":"parallel","branches":[[` + responseQuery + `],[` + responsePick + `]]}`, "branches[1][0].slot"},
		{`{"id":"maybe","type":"if","when":{"dead":true},"then":[` + responseQuery + `]},` + responsePick, "steps[1].slot"},
	} {
		if _, err := parseConfig([]byte(controlDocument(tc.steps)), ".json"); err == nil || !strings.Contains(err.At, tc.where) {
			t.Errorf("预检未指向 %s: %v", tc.where, err)
		}
	}
}

func TestResponseFieldErrorsAndDefaults(t *testing.T) {
	for _, tc := range []struct {
		slot, extra, code, at string
		want                  byte
	}{
		{`"4"`, "", "RESPONSE_TYPE", ".capture[0].type", 0},
		{"null", `,"default":3`, "RESPONSE_TYPE", ".capture[0].type", 0},
		{"missing", "", "RESPONSE_MISSING", ".capture[0].field", 0},
		{"missing", `,"default":3`, "", "", 3},
		{`"5"`, `,"convert":true`, "", "", 5},
		{"9", "", "RESPONSE_BINDING", "steps[1].slot", 0},
		{"2.1", "", "RESPONSE_TYPE", ".capture[0].type", 0},
	} {
		query := strings.Replace(responseQuery, `"type":"integer"`, `"type":"integer"`+tc.extra, 1)
		e, r, p := responseHarness(t, query+","+responsePick, 1)
		if err := r.start(1000); err != nil {
			t.Fatal(err)
		}
		id := strings.Fields(p.commands[0])[1]
		if tc.slot == "missing" {
			e.inbox.publish(1, responseRoute{"payload", "demo:reply"}, 1001, func() (responseEvent, bool) {
				return payloadEvent([]byte(fmt.Sprintf(`{"status":"ready","requestId":%q,"items":[]}`, id)))
			})
		} else {
			deliverResponse(e.inbox, 1, 1001, "demo:reply", id, tc.slot)
		}
		r.tick(1025)
		done, ok := r.completionEvent(1025)
		if !ok || done.ErrorCode != tc.code || !strings.HasSuffix(e.failureAt, tc.at) {
			t.Errorf("预期 %s %s，得到 %s %s", tc.code, tc.at, done.ErrorCode, e.failureAt)
		}
		if tc.code == "" && !bytes.Equal(p.slots, []byte{tc.want}) || tc.code != "" && len(p.slots) != 0 {
			t.Errorf("绑定异常 %v", p.slots)
		}
	}
}

func TestResponseParallelAndRepeat(t *testing.T) {
	two := strings.Replace(responseQuery, `"name":"slot"`, `"name":"other"`, 1)
	steps := `{"id":"repeat","type":"repeat","count":2,"steps":[{"id":"both","type":"parallel","branches":[[` + responseQuery + `],[` + two + `]]},` + responsePick + `,{"id":"extra","type":"switch_item","slot":"{{other}}"}]}`
	e, r, p := responseHarness(t, steps, 3)
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	last := ""
	for i, now := range []int64{1000, 1050} {
		if len(p.commands) != 2*(i+1) {
			t.Fatal("没有同时登记两个等待")
		}
		a, b := strings.Fields(p.commands[i*2])[1], strings.Fields(p.commands[i*2+1])[1]
		deliverResponse(e.inbox, 3, now+1, "demo:reply", last, "7")
		deliverResponse(e.inbox, 3, now+2, "demo:reply", b, fmt.Sprint(i+3))
		r.tick(now + 25)
		if len(p.slots) != 2*i {
			t.Fatal("并行未汇合就执行后续动作")
		}
		deliverResponse(e.inbox, 3, now+26, "demo:reply", a, fmt.Sprint(i+1))
		last = a
		r.tick(now + 50)
	}
	if r.terminalOutcome() != "succeeded" || !bytes.Equal(p.slots, []byte{1, 3, 2, 4}) {
		t.Fatalf("并行捕获串轮 %v", p.slots)
	}
}

func TestResponseRejectsUnsafeCommand(t *testing.T) {
	steps := `{"id":"read","type":"wait_response","source":"message","request":"/query {{requestId}}","capture":[{"name":"result","type":"string","field":"text"}]},
	{"id":"submit","type":"send_command","command":"/pick {{result}}"}`
	e, r, p := responseHarness(t, steps, 1)
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(p.commands[0])[1]
	e.inbox.publish(1, responseRoute{source: "message"}, 1001, func() (responseEvent, bool) {
		return responseEvent{token: id, fields: map[string]responseValue{"text": scalarValue("extra " + privateProbe)}}, true
	})
	r.tick(1010)
	event, ok := r.completionEvent(1010)
	if !ok || event.ErrorCode != "RESPONSE_BINDING" || len(p.commands) != 1 || strings.Contains(event.Message, privateProbe) {
		t.Fatal("不安全的命令参数未拦截")
	}
}

func TestResponseNativePosition(t *testing.T) {
	steps := `{"id":"correct","type":"wait_response","source":"position","match":[{"field":"x","equals":1.5}],"capture":[{"field":"z","name":"slot","type":"number"}]},
	{"id":"act","type":"if","when":{"var":"slot","equals":4},"then":[` + groupPick + `]}`
	e, r, p := responseHarness(t, steps, 1)
	client := &bot.Bot{}
	e.inbox.attach(client, e.group.responses)
	if client.OnPositionCorrection == nil || client.OnPayload != nil {
		t.Fatal("未按需安装观察接口")
	}
	start := time.Now().UnixMilli()
	if err := r.start(start); err != nil {
		t.Fatal(err)
	}
	client.OnPositionCorrection(session.PlayerPose{X: 1, Z: 3})
	r.tick(start + 25)
	if len(p.slots) > 0 {
		t.Fatal("未匹配的校正触发动作")
	}
	client.OnPositionCorrection(session.PlayerPose{X: 1.5, Z: 4})
	r.tick(start + 50)
	if !bytes.Equal(p.slots, []byte{2}) {
		t.Fatal("位置字段未绑定到条件")
	}
}

func TestResponseRejectMalformedPayload(t *testing.T) {
	for _, raw := range []string{`{}`, `{"requestId":"x","requestId":"x"}`, `{"requestId":"x"}{}`, strings.Repeat("x", maxResponseBytes+1)} {
		if _, ok := payloadEvent([]byte(raw)); ok {
			t.Fatal("接受了歧义或不完整的消息")
		}
	}
}

func TestResponseCaptureIsAtomic(t *testing.T) {
	steps := strings.Replace(responseQuery, `"capture":[`, `"capture":[{"name":"first","field":"status","type":"string"},`, 1)
	e, r, p := responseHarness(t, steps, 1)
	if err := r.start(10); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(p.commands[0])[1]
	deliverResponse(e.inbox, 1, 11, "demo:reply", id, `"bad"`)
	r.tick(35)
	if r.terminalOutcome() != "failed" || len(e.captured) > 0 || e.failureAt != "$.scenario.steps[0].capture[1].type" {
		t.Fatalf("类型错误后保留了部分捕获，位置 %s", e.failureAt)
	}
}

func TestResponseCancelPendingParallel(t *testing.T) {
	second := strings.Replace(responseQuery, `"name":"slot"`, `"name":"other"`, 1)
	e, r, p := responseHarness(t, `{"id":"p","type":"parallel","timeoutMs":100,"branches":[[`+responseQuery+`],[`+second+`]]},`+responsePick, 1)
	if err := r.start(10); err != nil {
		t.Fatal(err)
	}
	if len(p.commands) != 2 {
		t.Fatal("未启动并发请求")
	}
	r.tick(110)
	for _, command := range p.commands {
		deliverResponse(e.inbox, 1, 111, "demo:reply", strings.Fields(command)[1], "3")
	}
	r.tick(125)
	if r.terminalOutcome() != "failed" || len(e.inbox.waiting) != 0 || len(p.slots) != 0 || len(e.captured) != 0 {
		t.Fatal("父层超时后仍持有等待或提交了动作")
	}
}

func TestResponsePreciseMatches(t *testing.T) {
	a := responseValue{"number", "0.100000000000000001"}
	if a.equals(responseValue{"number", "0.1"}) || !a.equals(responseValue{"number", "100000000000000001e-18"}) {
		t.Fatal("匹配时丢失小数精度")
	}
}
