//go:build ipccompat

package ipccompat

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestPayloadExamples(t *testing.T) {
	checkIPCExamples(t, "payloads.md")
}

func TestPayloadSchema(t *testing.T) {
	c := loadContract(t)
	const tx = `{"cmd":"send_payload","id":"a","generation":1,"request_id":"tx","channel":"demo:req","data_base64":"`
	const rx = `{"event":"payload","id":"a","generation":1,"subscription_id":"s","category":"payload","channel":"demo:reply","data_base64":"`
	const watch = `{"cmd":"subscribe","id":"a","generation":1,"request_id":"watch","subscription_id":"s","category":"payload"`
	const ack = `{"event":"subscribed","id":"a","generation":1,"request_id":"watch","subscription_id":"s","category":"payload"`
	command := func(line string, valid bool) {
		t.Helper()
		err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line))
		if (err == nil) != valid {
			t.Fatalf("命令长度 %d，期望合法=%v", len(line), valid)
		}
	}
	event := func(line string, valid bool) {
		t.Helper()
		err := validateFrame(c.eventSchema, ipcclient.MaxEventBytes, []byte(line))
		if (err == nil) != valid {
			t.Fatalf("事件长度 %d，期望合法=%v", len(line), valid)
		}
	}
	for _, n := range []int{0, 1, 2, 3, 32766, 32767, 32768, 32769, 32770} {
		command(tx+base64.StdEncoding.EncodeToString(make([]byte, n))+`"}`, n <= 32767)
	}
	for _, n := range []int{0, 1, 2, 3, 1048576, 1048577} {
		event(rx+base64.StdEncoding.EncodeToString(make([]byte, n))+`"}`, n <= 1048576)
	}
	for _, invalid := range []string{"AB==", "AAB=", "AA", "AA-_", "A===", `AA==\n`, "AA==AA=="} {
		command(tx+invalid+`"}`, false)
		event(rx+invalid+`"}`, false)
	}
	command(watch+`,"channel":"demo:reply"}`, true)
	event(ack+`,"channel":"demo:reply","dropped":2}`, true)
	for _, channel := range []string{"", "DEMO:bad", "demo", "demo:", "demo:x:y", `bad:\u0000`, "minecraft:register", "minecraft:unregister", "demo:" + strings.Repeat("x", 124)} {
		command(watch+`,"channel":"`+channel+`"}`, false)
		event(ack+`,"channel":"`+channel+`"}`, false)
	}
	for _, bad := range []string{
		watch + `}`, strings.Replace(watch, `"payload"`, `"message"`, 1) + `,"channel":"demo:x"}`,
		strings.Replace(tx, `"generation":1,`, "", 1) + `"}`, strings.Replace(tx, "send_payload", "register_channel", 1) + `"}`,
		`{"cmd":"send_payload","id":"a","generation":1,"request_id":"tx","channel":"demo:req"}`,
		`{"cmd":"unregister_channel","id":"a","generation":0,"request_id":"tx","channel":"demo:req"}`,
	} {
		command(bad, false)
	}
	for _, bad := range []string{
		ack + `}`, ack + `,"channel":"demo:x","data_base64":""}`, rx + `","request_id":"tx"}`,
		rx + `","coalesced":1}`, strings.Replace(rx, `"subscription_id":"s",`, "", 1) + `"}`,
		strings.Replace(rx, `"payload"`, `"message"`, 1) + `"}`,
		`{"event":"payload","id":"a","generation":1,"subscription_id":"s","channel":"demo:x","category":"payload"}`,
	} {
		event(bad, false)
	}
}

func TestPayloadFixtureAssertions(t *testing.T) {
	c := loadContract(t)
	path := filepath.Join(c.dir, "payloads.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.decode([]byte(strings.Replace(string(raw), `"op":"payload"`, `"op":"drop"`, 1))); err == nil {
		t.Fatal("不应允许在断开步骤夹带频道和数据")
	}
	for _, s := range c.steps(t, path) {
		if len(s.Want) != 1 || s.Want[0].Event != "payload" {
			continue
		}
		want := s.Want[0]
		for _, change := range []func(*ipcclient.Event){
			func(e *ipcclient.Event) { e.ID = "another" },
			func(e *ipcclient.Event) { e.Generation++ },
			func(e *ipcclient.Event) { e.Channel = "demo:other" },
			func(e *ipcclient.Event) { e.SubscriptionID = "other" },
			func(e *ipcclient.Event) { e.DataBase64 = nil },
			func(e *ipcclient.Event) { e.Dropped++ },
		} {
			got := want
			change(&got)
			if matches(got, want) {
				t.Fatal("错投、数据缺失或丢弃计数未被发现")
			}
		}
		return
	}
	t.Fatal("缺少下行插件消息断言")
}
