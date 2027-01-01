//go:build ipccompat

package ipccompat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestIPCContract(t *testing.T) {
	c := loadContract(t)
	for _, name := range sessions {
		t.Run(name, func(t *testing.T) { c.steps(t, filepath.Join(c.dir, name+".json")) })
	}

	t.Run("legacy", func(t *testing.T) {
		// 未开启观察的旧连接没有 sequence 和 terminal。旧协商进程退出时可能没有队列统计。
		for _, line := range []string{
			`{"cmd":"ping","future_option":{"enabled":true}}`,
			`{"cmd":"spawn","id":"b","addr":"example.invalid:25565","username":"Probe","protocol":763}`,
			`{"cmd":"switch_item","id":"b"}`, `{"cmd":"quit"}`,
		} {
			if err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)); err != nil {
				t.Error(err)
			}
		}
		for _, line := range []string{
			`{"event":"ready","transport":"stdio-json","application_version":"v0.25.0","supported_ipc_versions":[1],"future_flag":true}`,
			`{"event":"connected","id":"b","game_protocol":763,"generation":1}`,
			`{"event":"disconnected","id":"b","game_protocol":763,"generation":1,"reason":"disconnect"}`,
			`{"event":"exiting","reason":"quit"}`,
		} {
			c.event(t, []byte(line))
		}
	})

	t.Run("negative", func(t *testing.T) {
		for _, line := range []string{
			`null`, `{}`, `{"cmd":"negotiate","ipc_versions":["1"]}`,
			`{"cmd":"spawn","id":"a","username":"Probe"}`,
			`{"cmd":"spawn","id":"a","username":"a\u0000b","addr":"example.invalid:25565"}`,
			`{"cmd":"ping","lifecycle_events":true}`,
			`{"cmd":"switch_item","id":"a","generation":1}`,
			`{"cmd":"switch_item","id":"a","slot":"2"}`,
			`{"cmd":"switch_item","id":"a","slot":32768}`,
			`{"cmd":"cancel","id":"a","request_id":"x"}`,
			`{"cmd":"subscribe","id":"a","subscription_id":"s","category":"block_change"}`,
			`{"cmd":"capabilities","required_actions":null}`,
			`{"cmd":"ping","request_id":null}`,
		} {
			if validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)) == nil {
				t.Errorf("误收命令 %s", line)
			}
		}
		for _, line := range []string{
			`{"event":"ready"}`, `{"event":"capabilities","ipc_version":1,"capabilities":{}}`,
			`{"event":"protocol_error","error_code":42,"error":"错误"}`,
			`{"event":"action_error","error":"错误","error_code":"invalid_json","fatal":"false"}`,
			`{"event":"spawned","id":"a","game_protocol":763,"generation":1,"sequence":3,"spawn_round":1,"request_id":"join"}`,
			`{"event":"respawned","id":"a","game_protocol":767,"generation":1,"sequence":4,"spawn_round":1}`,
			`{"event":"disconnected","id":"a","game_protocol":763,"generation":1,"sequence":3,"reason":"disconnect"}`,
			`{"event":"action","id":"a","generation":1,"request_id":"x","action":"dig","status":"accepted","terminal":true}`,
			`{"event":"action","id":"a","generation":1,"request_id":"x","action":"dig","status":"completed"}`,
			`{"event":"action","id":"a","generation":1,"request_id":"x","action":"dig","status":"timeout","terminal":true}`,
			`{"event":"telemetry","id":"a","generation":1,"category":"block_change","subscription_id":"s"}`,
			`{"event":"exiting","reason":"eof","request_id":"bye"}`,
		} {
			if validateFrame(c.eventSchema, ipcclient.MaxEventBytes, []byte(line)) == nil {
				t.Errorf("误收事件 %s", line)
			}
		}
	})

	t.Run("assertions", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(c.dir, "session.json"))
		if err != nil {
			t.Fatal(err)
		}
		bad := bytes.Replace(data, []byte(`"event":"ready"`), []byte(`"event":"ready","typo":true`), 1)
		if _, err := c.decode(bad); err == nil {
			t.Fatal("未知断言字段被忽略")
		}
		for _, s := range c.steps(t, filepath.Join(c.dir, "session.json")) {
			if s.Order != "by_request" {
				continue
			}
			w := s.Want
			if len(w) != 5 {
				t.Fatal("交错样例应包含两个请求的受理、终态和一个订阅样本")
			}
			if err := compareStep(s, []ipcclient.Event{w[0], w[2], w[4], w[3], w[1]}); err != nil {
				t.Fatalf("误拒跨请求交错: %v", err)
			}
			for _, bad := range [][]ipcclient.Event{
				w[:len(w)-1], append(slices.Clone(w), w[1]),
				{w[1], w[0], w[2], w[3], w[4]},
				{w[0], w[1], w[2], w[1], w[4]},
			} {
				if compareStep(s, bad) == nil {
					t.Fatal("遗漏、重复或逆序的终态未被检出")
				}
			}
			return
		}
		t.Fatal("缺少交错样例")
	})

	t.Run("late", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(c.dir, "late.json"))
		if err != nil {
			t.Fatal(err)
		}
		var scenario struct {
			Pending, Match json.RawMessage
			Ignore         []json.RawMessage
		}
		if err = strictDecode(data, &scenario); err != nil {
			t.Fatal(err)
		}
		parse := func(line []byte) ipcclient.Event {
			var e ipcclient.Event
			if err := strictDecode(line, &e); err != nil {
				t.Fatal(err)
			}
			if err := validateFrame(c.eventSchema, ipcclient.MaxEventBytes, line); err != nil {
				t.Fatal(err)
			}
			return e
		}
		pending, match := parse(scenario.Pending), parse(scenario.Match)
		// 正向样本必须来自实际回放的下一代请求，防止两组手写关联字段一起写错。
		for _, s := range c.steps(t, filepath.Join(c.dir, "lifecycle.json")) {
			if len(s.Want) != 2 || !reflect.DeepEqual(s.Want[0], pending) {
				continue
			}
			if len(scenario.Ignore) < 3 || compareStep(s, []ipcclient.Event{pending, match}) != nil {
				t.Fatal("下一代请求缺少正确终态或反例")
			}
			for _, line := range scenario.Ignore {
				late := parse(line)
				sameRequest := late.ID == pending.ID && late.Generation == pending.Generation && late.RequestID == pending.RequestID
				if !late.Terminal || sameRequest || compareStep(s, []ipcclient.Event{pending, late}) == nil {
					t.Fatal("旧代次、其他 Bot 或其他请求的终态被误认")
				}
			}
			return
		}
		t.Fatal("迟到样例找不到对应的真实请求")
	})
}

// 对照公开 Go 类型的全部线字段，防止新增的可选字段绕过契约校验。
func TestSchemaFields(t *testing.T) {
	c := loadContract(t)
	type object struct{ Properties map[string]json.RawMessage }
	for _, entry := range []struct {
		file string
		root reflect.Type
		defs map[string]reflect.Type
	}{
		{"command", reflect.TypeFor[ipcclient.Command](), nil},
		{"event", reflect.TypeFor[ipcclient.Event](), map[string]reflect.Type{
			"capabilities":   reflect.TypeFor[ipcclient.Capabilities](),
			"action":         reflect.TypeFor[ipcclient.CapabilityAction](),
			"stream":         reflect.TypeFor[ipcclient.EventStream](),
			"queue":          reflect.TypeFor[ipcclient.QueueStats](),
			"inventory":      reflect.TypeFor[ipcclient.InventorySnapshot](),
			"inventorySlot":  reflect.TypeFor[ipcclient.InventorySlot](),
			"inventoryItem":  reflect.TypeFor[ipcclient.InventoryItem](),
			"message":        reflect.TypeFor[ipcclient.Message](),
			"messageHistory": reflect.TypeFor[ipcclient.MessageHistory](),
			"block":          reflect.TypeFor[ipcclient.BlockChange](),
			"position":       reflect.TypeFor[ipcclient.PositionCorrection](),
		}},
	} {
		data, err := os.ReadFile(filepath.Join(c.dir, entry.file+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			object
			Defs map[string]object `json:"$defs"`
		}
		if err = json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		check := func(typ reflect.Type, spec object) {
			fields := make(map[string]bool)
			for _, f := range reflect.VisibleFields(typ) {
				key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				fields[key] = true
				if _, ok := spec.Properties[key]; !ok {
					t.Errorf("%s 新增的字段 %s 未写入契约", typ, key)
				}
			}
			for key := range spec.Properties {
				if !fields[key] {
					t.Errorf("%s 已丢失契约中的字段 %s", typ, key)
				}
			}
		}
		check(entry.root, doc.object)
		for name, typ := range entry.defs {
			check(typ, doc.Defs[name])
		}
	}
}
