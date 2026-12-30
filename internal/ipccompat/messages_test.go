//go:build ipccompat

package ipccompat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

// 消费端复制文档命令时也应得到与实际会话相同的约束。此处只读取公开示例，不依赖实现源码。
func TestMessageExamples(t *testing.T) {
	checkIPCExamples(t, "messages.md")
}

func checkIPCExamples(t *testing.T, filename string) {
	t.Helper()
	c := loadContract(t)
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "ipc", filename))
	if err != nil {
		t.Fatal(err)
	}
	var block bool
	var commands, events int
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch line {
		case "```json", "```jsonl":
			block = true
			continue
		case "```":
			block = false
			continue
		}
		if !block || line == "" {
			continue
		}
		raw := []byte(line)
		var header struct{ Cmd, Event string }
		if err := json.Unmarshal(raw, &header); err != nil || (header.Cmd == "") == (header.Event == "") {
			t.Fatalf("消息指南第 %d 行不是独立的命令或事件", i+1)
		}
		if header.Cmd != "" {
			if validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, raw) != nil || strictDecode(raw, new(ipcclient.Command)) != nil {
				t.Errorf("消息指南第 %d 行命令与 IPC 契约不符", i+1)
			}
			commands++
		} else {
			if validateFrame(c.eventSchema, ipcclient.MaxEventBytes, raw) != nil || strictDecode(raw, new(ipcclient.Event)) != nil {
				t.Errorf("消息指南第 %d 行事件与 IPC 契约不符", i+1)
			}
			events++
		}
	}
	if commands == 0 || events == 0 || block {
		t.Fatal("消息指南缺少可验证的命令或事件，或代码块未闭合")
	}
}

func TestMessageSchema(t *testing.T) {
	c := loadContract(t)
	const wait = `{"cmd":"wait_message","id":"a","request_id":"w","generation":1,`
	const sub = `{"cmd":"subscribe","id":"a","request_id":"s","subscription_id":"feed",`
	for _, line := range []string{
		wait + `"text":"就绪","after_cursor":0,"spawn_round":1,"literal_only":true}`,
		wait + `"contains":"完成","since_ms":0,"timeout_ms":0}`,
		sub + `"category":"message","include_component":true}`,
		`{"cmd":"cancel","id":"a","request_id":"c","target_request_id":"w","generation":2}`,
	} {
		if err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	for n, line := range []string{
		wait + `"text":""}`, wait + `"text":"a","contains":"b"}`, wait + `"text":"a","message_kind":"title"}`,
		wait + `"text":"a","after_cursor":0,"since_ms":0}`, wait + `"text":"a","since_ms":-1}`,
		wait + `"text":"a","after_cursor":-1}`, wait + `"text":"a","timeout_ms":86400001}`,
		wait + `"text":"a","include_component":true}`, wait + `"contains":"` + strings.Repeat("x", 1025) + `"}`,
		`{"cmd":"wait_message","id":"a","generation":1,"text":"x"}`,
		`{"cmd":"wait_message","request_id":"w","id":"a","text":"x"}`,
		`{"cmd":"wait_message","request_id":"w","id":"a","generation":0,"text":"x"}`,
		sub + `"category":"block_change","include_component":true}`,
		`{"cmd":"ping","after_cursor":0}`, `{"cmd":"command","id":"a","text":"a","literal_only":true}`,
	} {
		if validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)) == nil {
			t.Errorf("错误消息命令 %d 被接受", n)
		}
	}
	const feed = `{"event":"message","id":"a","generation":1,"category":"message","subscription_id":"feed","message":`
	const completed = `{"event":"action","id":"a","generation":1,"request_id":"w","action":"wait_message","status":"completed","terminal":true`
	const msg = `{"cursor":1,"received_at_ms":1700000000000,"spawn_round":1,"kind":"system","packet":"system_chat","text":"就绪","literal":true}`
	c.event(t, []byte(feed+msg+`,"dropped":3}`))
	c.event(t, []byte(completed+`,"message":`+msg+`}`))
	c.event(t, []byte(feed+strings.Replace(msg, `"text":"就绪"`, `"text":"","text_omitted":true,"component_omitted":true`, 1)+`}`))
	for n, line := range []string{
		completed + `}`, completed + `,"message":` + msg[:len(msg)-1] + `,"component":"不应泄露"}}`,
		strings.Replace(completed, "completed", "cancelled", 1) + `,"error":"取消","error_code":"ACTION_CANCELLED","message":` + msg + `}`,
		feed + msg + `,"request_id":"w"}`, feed + msg[:len(msg)-1] + `,"text_omitted":true}}`,
		feed + msg[:len(msg)-1] + `,"component":"冲突","component_omitted":true}}`,
		feed + strings.Replace(msg, "system_chat", "player_chat", 1) + `}`,
		feed + strings.Replace(msg, `"cursor":1`, `"cursor":0`, 1) + `}`,
		feed + strings.Replace(msg, `"literal":true`, `"literal":"true"`, 1) + `}`,
	} {
		if validateFrame(c.eventSchema, ipcclient.MaxEventBytes, []byte(line)) == nil {
			t.Errorf("错误消息事件 %d 被接受", n)
		}
	}
}

func TestMessageFixtureAssertions(t *testing.T) {
	c := loadContract(t)
	checked := 0
	for _, s := range c.steps(t, filepath.Join(c.dir, "messages.json")) {
		for _, want := range s.Want {
			if want.Message == nil {
				continue
			}
			checked++
			got := want
			m := *want.Message
			got.Message = &m
			m.ReceivedAtMS++
			if !matches(got, want) {
				t.Fatal("接收时间应随实际运行变化")
			}
			m.ReceivedAtMS = 0
			if matches(got, want) {
				t.Fatal("未检查接收时间")
			}
			m = *want.Message
			m.Cursor++
			if matches(got, want) {
				t.Fatal("消息游标差异未检出")
			}
			m = *want.Message
			m.Text += "额外内容"
			if matches(got, want) {
				t.Fatal("消息内容差异未检出")
			}
		}
	}
	if checked == 0 {
		t.Fatal("消息回放缺少正文断言")
	}
	data, err := os.ReadFile(filepath.Join(c.dir, "messages.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.decode(bytes.Replace(data, []byte(`"cursor":`), []byte(`"typo":0,"cursor":`), 1)); err == nil {
		t.Fatal("样例中未知的消息字段不能被忽略")
	}
}
