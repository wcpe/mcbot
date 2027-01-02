//go:build ipccompat

package ipccompat

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/wcpe/mcbot/ipcclient"
)

var sessions = []string{"session", "lifecycle", "failure", "messages", "payloads"}

type contract struct {
	dir                        string
	commandSchema, eventSchema *jsonschema.Schema
}

type peerOp struct {
	ID         string
	Op         string
	Slot       *byte
	Text       string
	Channel    string
	DataBase64 *string `json:"data_base64"`
}

type step struct {
	Send  []ipcclient.Command
	Want  []ipcclient.Event
	Peer  []peerOp
	Order string
	EOF   bool
}

// 只带走公开文件，避免隐式依赖仓库布局、未发布的生成文件或外部 Schema。
func loadContract(t *testing.T) contract {
	t.Helper()
	dir := t.TempDir()
	for _, name := range append(slices.Clone(sessions), "late", "command.schema", "event.schema") {
		file := name + ".json"
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", "ipc", "v1", file))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	compile := func(name string) *jsonschema.Schema {
		data, err := os.ReadFile(filepath.Join(dir, name+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		c := jsonschema.NewCompiler()
		id := "urn:mcbot:ipc:v1:" + name
		if err = c.AddResource(id, doc); err != nil {
			t.Fatal(err)
		}
		s, err := c.Compile(id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return contract{dir, compile("command"), compile("event")}
}

func validateFrame(schema *jsonschema.Schema, limit int, data []byte) error {
	if len(data) > limit || !utf8.Valid(data) || bytes.IndexByte(data, '\n') >= 0 || !json.Valid(data) {
		return errors.New("不是预算内的单行 UTF-8 帧")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return schema.Validate(doc)
}

// 执行时允许对端扩充字段。固定样例的命令和断言则严格解码，拼错字段不能静默通过。
func strictDecode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("样例包含多余内容")
	}
	return nil
}

func (c contract) decode(data []byte) ([]step, error) {
	var raw []struct {
		Send, Want []json.RawMessage
		Peer       []peerOp
		Order      string
		EOF        bool
	}
	if err := strictDecode(data, &raw); err != nil {
		return nil, err
	}
	steps := make([]step, len(raw))
	for i, r := range raw {
		if r.Send == nil || len(r.Want) == 0 || (r.EOF && i != len(raw)-1) || !slices.Contains([]string{"", "by_request", "by_bot"}, r.Order) {
			return nil, fmt.Errorf("第 %d 步缺少命令或事件，或顺序、EOF 设置无效", i+1)
		}
		s := step{Peer: r.Peer, Order: r.Order, EOF: r.EOF}
		for _, op := range s.Peer {
			message := op.Op == "system" || op.Op == "overlay"
			if message != (op.Text != "") || len(op.Text) > 1024 {
				return nil, fmt.Errorf("第 %d 步下行正文缺失、过长或操作类型错误", i+1)
			}
			payload := op.Op == "payload" || op.Op == "expect_payload"
			if payload != (op.Channel != "") || payload != (op.DataBase64 != nil) || len(op.Channel) > 128 {
				return nil, fmt.Errorf("第 %d 步对端频道或数据字段无效", i+1)
			}
			if payload {
				data, err := base64.StdEncoding.DecodeString(*op.DataBase64)
				if err != nil || base64.StdEncoding.EncodeToString(data) != *op.DataBase64 || len(data) > 1024 {
					return nil, fmt.Errorf("第 %d 步对端数据无效或超出样例预算", i+1)
				}
			}
			if op.ID == "" || (op.Op == "slot") != (op.Slot != nil) || !slices.Contains([]string{"login", "reject", "finish", "position", "respawn", "slot", "block", "drop", "system", "overlay", "payload", "expect_payload"}, op.Op) {
				return nil, fmt.Errorf("第 %d 步对端操作无效", i+1)
			}
		}
		for _, line := range r.Send {
			var cmd ipcclient.Command
			if err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, line); err != nil {
				return nil, fmt.Errorf("第 %d 步命令: %w", i+1, err)
			}
			if err := strictDecode(line, &cmd); err != nil {
				return nil, err
			}
			s.Send = append(s.Send, cmd)
		}
		for _, line := range r.Want {
			var e ipcclient.Event
			if err := validateFrame(c.eventSchema, ipcclient.MaxEventBytes, line); err != nil {
				return nil, fmt.Errorf("第 %d 步期望: %w", i+1, err)
			}
			if err := strictDecode(line, &e); err != nil {
				return nil, err
			}
			s.Want = append(s.Want, e)
		}
		steps[i] = s
	}
	if len(steps) == 0 || len(steps[0].Send) != 0 || len(steps[0].Want) != 1 || steps[0].Want[0].Event != "ready" {
		return nil, errors.New("会话必须从读取 ready 开始")
	}
	last := steps[len(steps)-1]
	if e := last.Want[len(last.Want)-1]; e.Event != "exiting" || last.EOF != (e.Reason == "eof") {
		return nil, errors.New("会话的退出事件与输入结束方式不符")
	}
	return steps, nil
}

func (c contract) steps(t *testing.T, file string) []step {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := c.decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

func (c contract) event(t *testing.T, line []byte) ipcclient.Event {
	t.Helper()
	if err := validateFrame(c.eventSchema, ipcclient.MaxEventBytes, line); err != nil {
		t.Fatalf("CLI 原始输出不符合事件契约，帧长 %d 字节: %v", len(line), err)
	}
	var ev ipcclient.Event
	if err := json.Unmarshal(line, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func assertStep(t *testing.T, index int, s step, got []ipcclient.Event) {
	t.Helper()
	if err := compareStep(s, got); err != nil {
		t.Fatalf("第 %d 步: %v", index+1, err)
	}
}

func compareStep(s step, got []ipcclient.Event) error {
	if len(got) != len(s.Want) {
		return fmt.Errorf("实际 %d 帧，期望 %d 帧", len(got), len(s.Want))
	}
	want := slices.Clone(s.Want)
	if s.Order != "" {
		// 退出永远是最后一行，分组不能掩盖抢跑。稳定排序保留组内因果顺序。
		for i, e := range got {
			if e.Event == "exiting" && i != len(got)-1 {
				return errors.New("退出后仍有事件")
			}
		}
		byKey := func(a, b ipcclient.Event) int {
			bot := cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Generation, b.Generation))
			if s.Order == "by_bot" {
				return bot
			}
			return cmp.Or(bot, cmp.Compare(a.RequestID, b.RequestID), cmp.Compare(a.SubscriptionID, b.SubscriptionID))
		}
		got = slices.Clone(got)
		slices.SortStableFunc(got, byKey)
		slices.SortStableFunc(want, byKey)
	}
	for i, ev := range got {
		if !matches(ev, want[i]) {
			return fmt.Errorf("第 %d 项不匹配，期望 %s/%s/%s，收到 %s/%s/%s，代次 %d，序号 %d", i+1, want[i].Event, want[i].Status, want[i].ErrorCode, ev.Event, ev.Status, ev.ErrorCode, ev.Generation, ev.Sequence)
		}
	}
	return nil
}

func containsAll[T comparable](got, want []T) bool {
	for _, item := range want {
		if !slices.Contains(got, item) {
			return false
		}
	}
	return true
}

// 可扩展清单必须保留旧能力及其可用条件。仅忽略版本、诊断文案和受调度影响的峰值。
func matches(got, want ipcclient.Event) bool {
	if got.ApplicationVersion != "" {
		if want.ApplicationVersion == "" {
			return false
		}
		got.ApplicationVersion = want.ApplicationVersion
	}
	if got.Error != "" && want.Error != "" {
		got.Error = want.Error
	}
	if got.ErrorCode == "CONNECT_ENDED" && got.Reason != "" {
		got.Reason = want.Reason
	}
	if q := got.Queue; q != nil && want.Queue != nil {
		if q.PeakControlFrames <= 0 || q.PeakControlBytes <= 0 {
			return false
		}
		stats := *q
		stats.PeakControlFrames, stats.PeakControlBytes = want.Queue.PeakControlFrames, want.Queue.PeakControlBytes
		got.Queue = &stats
	}
	if g, w := got.Capabilities, want.Capabilities; g != nil && w != nil {
		if g.ApplicationVersion == "" || g.EventStream == nil || w.EventStream == nil ||
			!containsActions(g.Actions, w.Actions) || !containsAll(g.Events, w.Events) ||
			!containsAll(g.SupportedGameProtocols, w.SupportedGameProtocols) ||
			!containsAll(g.EventStream.Categories, w.EventStream.Categories) ||
			!containsAll(g.CLIModProfiles, w.CLIModProfiles) || !containsAll(g.IPCSpawnProfiles, w.IPCSpawnProfiles) || !containsAll(g.WorkerFeatures, w.WorkerFeatures) {
			return false
		}
		caps, stream := *g, *g.EventStream
		stream.Categories = w.EventStream.Categories
		caps.ApplicationVersion, caps.EventStream = w.ApplicationVersion, &stream
		if w.ServerJavaMajor == 0 {
			caps.ServerJavaMajor = 0
		}
		if w.GameVersionAliases == nil {
			caps.GameVersionAliases = nil
		}
		if w.GameProtocolStatus == "" {
			caps.GameProtocolStatus = ""
		}
		if w.GameFeatures == nil {
			caps.GameFeatures = nil
		}
		if w.ServerHandshake == "" {
			caps.ServerHandshake = ""
		}
		caps.Actions, caps.Events, caps.SupportedGameProtocols = w.Actions, w.Events, w.SupportedGameProtocols
		caps.CLIModProfiles, caps.IPCSpawnProfiles, caps.WorkerFeatures = w.CLIModProfiles, w.IPCSpawnProfiles, w.WorkerFeatures
		got.Capabilities = &caps
	}
	if g, w := got.Message, want.Message; g != nil && w != nil {
		// 接收时刻由运行中的客户端填写。只替换时钟，不放宽游标、轮次、正文或组件断言。
		if g.ReceivedAtMS <= 0 || w.ReceivedAtMS <= 0 {
			return false
		}
		m := *g
		m.ReceivedAtMS = w.ReceivedAtMS
		got.Message = &m
	}
	return reflect.DeepEqual(got, want)
}

// 旧版样例没有线上包名。只忽略它没有声明的新字段，保留已有名称和可用性检查。
func containsActions(got, want []ipcclient.CapabilityAction) bool {
	for _, required := range want {
		found := false
		for _, actual := range got {
			if required.WirePacket == "" {
				actual.WirePacket = ""
			}
			if actual == required {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
