package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	failureRequest = `{"id":"buy","type":"wait_response","source":"payload","request":"/purchase {{requestId}}","channel":"demo:reply","timeoutMs":250}`
	failureMarker  = `{"id":"undo","type":"switch_item","slot":6}`
	cleanupMarker  = `{"id":"reset","type":"switch_item","slot":7}`
	longCleanup    = `{"id":"long","type":"wait","durationMs":5000}`
)

func failureDocument(steps, onFailure, cleanup string) string {
	return fmt.Sprintf(`{"schemaVersion":1,"server":{"address":"127.0.0.1:25565"},
		"groups":[{"name":"demo","usernames":["DemoBot"],"reconnectAttempts":1}],
		"run":{"timeoutMs":4000,"cleanupTimeoutMs":500},
		"scenario":{"key":"workflow","steps":[%s],"onFailure":[%s],"cleanup":[%s]}}`, steps, onFailure, cleanup)
}

func retryQuery(attempts int) string {
	return strings.Replace(responseQuery, `"timeoutMs":200`, fmt.Sprintf(`"timeoutMs":200,"retry":{"maxAttempts":%d,"backoffMs":100,"idempotent":true}`, attempts), 1)
}

func TestFailurePreflight(t *testing.T) {
	base := failureDocument(retryQuery(2), failureMarker, cleanupMarker)
	for _, tc := range []struct{ from, to, pos string }{
		{`"idempotent":true`, `"idempotent":false`, "steps[0]"},
		{`,"idempotent":true`, "", "steps[0]"},
		{`"maxAttempts":2`, `"maxAttempts":5`, "steps[0]"},
		{`"backoffMs":100`, `"backoffMs":0`, "steps[0]"},
		{`"cleanupTimeoutMs":500`, `"cleanupTimeoutMs":3000`, "cleanupTimeoutMs"},
		{retryQuery(2), `{"id":"post","type":"send_command","command":"/submit","retry":{"maxAttempts":2,"idempotent":true}}`, "steps[0]"},
		{failureMarker, groupGate, "onFailure"},
		{cleanupMarker, failureRequest, "cleanup"},
		{cleanupMarker, cleanupMarker + "," + cleanupMarker, "cleanup[1]"},
		{cleanupMarker, responsePick, "cleanup[0]"},
	} {
		raw := strings.Replace(base, tc.from, tc.to, 1)
		if p, e := parseConfig([]byte(raw), ".json"); p != nil || e == nil || !strings.Contains(e.At, tc.pos) {
			t.Errorf("应在 %s 拒绝，实际 %v", tc.pos, e)
		}
	}
	// 仅等待原生消息没有请求副作用，可以显式选择多次等待。
	requireLaunchPlan(t, controlDocument(`{"id":"read","type":"wait_response","source":"block_change","match":[{"field":"x","equals":2}],"retry":{"maxAttempts":2}}`))
}

func TestFailureRetryClock(t *testing.T) {
	for _, mode := range []string{"success", "exhaust", "cancel", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			e, r, probe := responseHarness(t, retryQuery(3)+","+responsePick, 1)
			e.member = &memberSummary{}
			e.phase = "main"
			if err := r.start(1000); err != nil {
				t.Fatal(err)
			}
			if len(probe.commands) != 1 {
				t.Fatal("未发送初始请求")
			}
			old := strings.Fields(probe.commands[0])[1]
			if mode == "invalid" {
				deliverResponse(e.inbox, 1, 1100, "demo:reply", old, `"bad"`)
				r.tick(1125)
				r.tick(2000)
				if len(probe.commands) != 1 || r.terminalOutcome() != "failed" || e.member.Attempts[0].Response != "invalid" {
					t.Fatal("非超时错误重新提交了请求")
				}
				return
			}
			r.tick(1200)
			if len(e.inbox.waiting) != 0 || e.failureAt != "" {
				t.Fatal("退避期间保留了等待或标记了终态失败")
			}
			r.tick(1299)
			if len(probe.commands) != 1 {
				t.Fatal("退避未结束就发送")
			}
			if mode == "cancel" {
				r.cancel("cancel", 1299)
				r.tick(1700)
				if len(probe.commands) != 1 || r.terminalOutcome() != "cancelled" {
					t.Fatal("取消后重试")
				}
				return
			}
			r.tick(1300)
			if len(probe.commands) != 2 {
				t.Fatal("第二次请求遗漏")
			}
			fresh := strings.Fields(probe.commands[1])[1]
			if fresh == old {
				t.Fatal("重用请求标识")
			}
			deliverResponse(e.inbox, 1, 1320, "demo:reply", old, "2")
			if mode == "success" {
				deliverResponse(e.inbox, 1, 1330, "demo:reply", fresh, "4")
				r.tick(1350)
				if !bytes.Equal(probe.slots, []byte{4}) || r.terminalOutcome() != "succeeded" || e.failureAt != "" {
					t.Fatal("迟到响应或历史失败污染了下一轮")
				}
			} else {
				for _, now := range []int64{1500, 1600, 1800, 2000} {
					r.tick(now)
				}
				if r.terminalOutcome() != "failed" || len(probe.commands) != 3 || len(probe.slots) != 0 || e.failureAt != "$.scenario.steps[0]" {
					t.Fatal("超出次数或终态错误")
				}
			}
			rows := e.member.Attempts
			if len(rows) != 3 || rows[0].RequestRef == rows[1].RequestRef || rows[1].Attempt != 2 || rows[0].Response != "unconfirmed" {
				t.Fatal("尝试关联错误")
			}
			if len(e.inbox.waiting) != 0 {
				t.Fatal("等待未释放")
			}
		})
	}
}

// 以对端读到 EOF 为界，拒绝未列入预期的重发命令，包括已经超时的购买动作。
func expectFinalPackets(t *testing.T, p *batchPeer, want ...byte) {
	t.Helper()
	var slots []byte
	for f := configFrame(t, p.r); len(f) > 0; f = configFrame(t, p.r) {
		switch f[0] {
		case 0x04:
			t.Fatal("观察到额外命令")
		case 0x28:
			if len(f) != 3 || binary.BigEndian.Uint16(f[1:]) > 8 {
				t.Fatal("无效切槽")
			}
			slots = append(slots, f[2])
		}
	}
	if !bytes.Equal(slots, want) {
		t.Fatalf("服务端实际动作 %v，预期 %v", slots, want)
	}
}

func TestFailureWire(t *testing.T) {
	for _, mode := range []string{"normal", "failure", "cancel", "total-timeout", "cleanup-timeout", "secondary", "failure-timeout", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			request, fail, cleanup := failureRequest, failureMarker, cleanupMarker
			code := "RESPONSE_TIMEOUT"
			want := []byte{6, 7}
			switch mode {
			case "normal":
				request, code, want = groupPick, "", []byte{2, 7}
			case "cancel":
				code, want = "RUN_CANCELLED", []byte{7}
			case "total-timeout":
				request = strings.Replace(request, "250", "3500", 1)
				code = "RUN_TIMEOUT"
			case "cleanup-timeout":
				request, cleanup, code, want = groupPick, longCleanup+","+cleanupMarker, "CLEANUP_TIMEOUT", []byte{2}
			case "secondary":
				cleanup, want = longCleanup+","+cleanupMarker, []byte{6}
			case "failure-timeout":
				fail, want = longCleanup+","+failureMarker, []byte{7}
			case "disconnect":
				code = "DISCONNECTED"
			}
			doc := failureDocument(request, fail, cleanup)
			if mode == "total-timeout" {
				doc = strings.Replace(doc, "4000", "1200", 1)
			}
			f := startBatchFixture(t, doc)
			p := f.accept(t)
			p.spawn(t)
			var token string
			if request != groupPick {
				cmd := receiveResponseCommand(t, p, 0)
				if len(cmd) != 2 || cmd[0] != "purchase" {
					t.Fatal("首次请求错误")
				}
				token = cmd[1]
			}
			switch mode {
			case "cancel":
				f.cancel()
				f.cancel()
			case "disconnect":
				p.Close()
			}
			began := time.Now()
			if mode != "disconnect" {
				expectFinalPackets(t, p, want...)
			}
			f.expectDone(t, code)
			if time.Since(began) > 3*time.Second {
				t.Fatal("未在预算内退出")
			}
			summary := f.report.Summary
			if summary == nil || summary.ServerAssertion != "not_evaluated" || len(summary.Members) != 1 {
				t.Fatal("缺少本地执行摘要")
			}
			m := summary.Members[0]
			if token != "" {
				hash := sha256.Sum256([]byte(token))
				if len(m.Attempts) == 0 || m.Attempts[0].RequestRef != fmt.Sprintf("%x", hash[:12]) || m.Attempts[0].Response != "unconfirmed" {
					t.Fatal("副作用请求缺少脱敏关联")
				}
			}
			switch mode {
			case "secondary":
				if m.Cleanup.Code != "CLEANUP_TIMEOUT" || m.Main.Code != code || m.Main.At != "$.scenario.steps[0]" {
					t.Fatal("清理错误覆盖了主失败")
				}
			case "failure-timeout":
				if m.OnFailure.Code != "FAILURE_TIMEOUT" || m.Cleanup.Status != "succeeded" {
					t.Fatal("失败分支耗尽清理时间")
				}
			case "cleanup-timeout":
				if m.Main.Status != "succeeded" || m.Cleanup.Code != code {
					t.Fatal("清理错误未独立报告")
				}
			case "disconnect":
				if m.Cleanup.Status != "unavailable" || m.Generation != 1 {
					t.Fatal("断线后错误地重入或报告清理成功")
				}
			case "normal", "cancel":
				if m.OnFailure.Status != "skipped" || m.Cleanup.Status != "succeeded" {
					t.Fatal("正常或取消路径错误")
				}
			default:
				if m.OnFailure.Status != "succeeded" || m.Cleanup.Status != "succeeded" {
					t.Fatal("未执行收尾步骤")
				}
			}
		})
	}
}

func TestFailureCLI(t *testing.T) {
	bin := buildIPCTestBinary(t)
	t.Chdir(t.TempDir())
	t.Setenv("MC_TESTKIT_E2E_RESULT_FILE", filepath.Join(t.TempDir(), "forbidden.properties"))
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	signals := []os.Signal{nil}
	if runtime.GOOS != "windows" {
		signals = append(signals, os.Interrupt, syscall.SIGTERM)
	}
	for _, sig := range signals {
		interrupt := sig != nil
		raw := strings.Replace(failureDocument(failureRequest, failureMarker, cleanupMarker), "127.0.0.1:25565", ln.Addr().String(), 1)
		if interrupt {
			raw = strings.Replace(raw, "250", "3000", 1)
		}
		writeScenarioFixture(t, "scenario.json", raw)
		p := startProcessProbe(t, bin, "run", "scenario.json", "--json")
		c, r := acceptConfigClient(t, ln, "DemoBot")
		peer := &batchPeer{Conn: c, r: r}
		peer.spawn(t)
		cmd := receiveResponseCommand(t, peer, 0)
		status := 1
		if interrupt {
			if err := p.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			status = 130
			if sig == syscall.SIGTERM {
				status = 143
			}
			expectFinalPackets(t, peer, 7)
		} else {
			expectFinalPackets(t, peer, 6, 7)
		}
		report := configResult(t, p, status)
		if report.Summary == nil || report.Summary.ExitCode != status || report.Summary.RunRef == "" || report.Summary.ScenarioRef == "" || len(report.Summary.Members) != 1 {
			t.Fatal("进程状态与运行报告不一致")
		}
		if len(cmd) != 2 || strings.Contains(p.out.String(), cmd[1]) || strings.Contains(p.out.String(), "purchase") || strings.Contains(p.out.String(), "workflow") {
			t.Fatal("报告泄露原始输入")
		}
		if _, err := os.Stat(os.Getenv("MC_TESTKIT_E2E_RESULT_FILE")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("客户端生成了服务端业务结果")
		}
		if entries, err := os.ReadDir("."); err != nil || len(entries) != 1 {
			t.Fatal("运行目录残留额外产物")
		}
	}
}

func TestFailureExample(t *testing.T) {
	plan, e := loadConfig("testdata/failure.yaml")
	if e != nil {
		t.Fatal(e)
	}
	g := plan.Groups[0]
	if len(g.Scenario.Steps) != 3 || g.Scenario.Steps[1].MaxAttempts != 3 || g.Scenario.Steps[1].RetryBackoffMS != 150 || g.cleanupTimeoutMS != 1000 || len(g.cleanup.Steps) != 2 || len(g.onFailure.Steps) != 1 {
		t.Fatal("文档样例未按声明解析")
	}
}

func TestFailureRetryWire(t *testing.T) {
	query := strings.Replace(retryQuery(2), `"timeoutMs":200`, `"timeoutMs":500`, 1)
	f := startBatchFixture(t, failureDocument(query+","+responsePick, failureMarker, cleanupMarker))
	p := f.accept(t)
	p.spawn(t)
	first, second := receiveResponseCommand(t, p, 0), receiveResponseCommand(t, p, 0)
	if len(first) != 2 || len(second) != 2 || first[1] == second[1] {
		t.Fatal("两次独立查询缺少不同标识")
	}
	for i, cmd := range [][]string{first, second} {
		sendResponsePayload(t, p, "demo:reply", fmt.Sprintf(`{"requestId":%q,"status":"ready","items":[{"slot":%d}]}`, cmd[1], i+2))
	}
	expectFinalPackets(t, p, 3, 7)
	f.expectDone(t, "")
	m := f.report.Summary.Members[0]
	if m.Main.Status != "succeeded" || m.OnFailure.Status != "skipped" || len(m.Attempts) != 4 || m.Attempts[1].Response != "matched" || m.Attempts[0].Code != "RESPONSE_TIMEOUT" {
		t.Fatal("重试成功仍走失败路径或报告不完整")
	}
}

func TestFailureCancelsPeers(t *testing.T) {
	doc := strings.NewReplacer(`["DemoBot"]`, `["DemoBot","Second","Queued"]`, `"timeoutMs":4000`, `"timeoutMs":6000,"maxConcurrent":2`).Replace(failureDocument(strings.Replace(failureRequest, "250", "3000", 1), failureMarker, cleanupMarker))
	f := startBatchFixture(t, doc)
	peers := []*batchPeer{f.accept(t), f.accept(t)}
	for _, peer := range peers {
		peer.spawn(t)
		if cmd := receiveResponseCommand(t, peer, 0); len(cmd) != 2 {
			t.Fatal("未收到请求")
		}
	}
	if peers[0].name != "DemoBot" {
		peers[0], peers[1] = peers[1], peers[0]
	}
	peers[0].Close()
	expectFinalPackets(t, peers[1], 7)
	f.expectDone(t, "DISCONNECTED")
	s := f.report.Summary
	if s.FailedBot != 1 || s.Members[1].Main.Status != "cancelled" || s.Members[1].Cleanup.Status != "succeeded" || s.Members[2].Main.Status != "not_started" || s.Members[2].Generation != 0 {
		t.Fatal("首错未保留、其他成员未清理或启动了排队成员")
	}
}

func TestFailureBoundedHistory(t *testing.T) {
	const pair = `{"id":"loop","type":"repeat","count":32,"steps":[{"id":"a","type":"switch_item","slot":1},{"id":"b","type":"switch_item","slot":2}]}`
	e, r, p := responseHarness(t, pair+","+groupPick, 1)
	e.member = &memberSummary{}
	e.phase = "main"
	if err := r.start(1000); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 32; i++ {
		r.tick(1000 + int64(i*25))
	}
	if r.terminalOutcome() != "succeeded" || len(p.slots) != 65 || len(e.member.Attempts) != 64 || e.member.Omitted != 2 || e.member.Attempts[63].At != "$.scenario.steps[1]" {
		t.Fatal("有界历史未保留尾部终态或丢弃计数不符")
	}
}
