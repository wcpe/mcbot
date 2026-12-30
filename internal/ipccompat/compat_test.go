//go:build ipccompat

// Package ipccompat 用两个独立的控制端回放同一份公共 IPC 契约。
package ipccompat

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/testkit"
)

type step struct {
	Send []ipcclient.Command
	Want []ipcclient.Event
}

func TestIPCCompatibility(t *testing.T) {
	name := "mcbot-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// CI 必须使用刚校验过的发行制品，只有直接运行本地测试时才构建一次。
	dist := os.Getenv("MCBOT_TEST_DIST")
	if dist == "" {
		dist = t.TempDir()
		build := exec.Command("go", "build", "-mod=readonly", "-o", filepath.Join(dist, name), "github.com/wcpe/mcbot/cmd/mcbot")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("构建 mcbot: %v %s", err, out)
		}
	}
	binaryPath := filepath.Join(dist, name)
	data, err := os.ReadFile("testdata/session.json")
	if err != nil {
		t.Fatal(err)
	}
	var steps []step
	// 只对固定样例严格校验，防止字段拼错时输入和预期同时被静默忽略。
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&steps); err != nil {
		t.Fatal(err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		t.Fatal("会话样例包含多余内容")
	}
	if len(steps) == 0 || len(steps[0].Want) != 1 || steps[0].Want[0].Event != "ready" {
		t.Fatal("会话样例必须从读取 ready 开始")
	}
	for _, client := range []string{"Go", "Node"} {
		t.Run(client, func(t *testing.T) {
			t.Run("session", func(t *testing.T) {
				testSession(t, binaryPath, client, steps)
			})
			t.Run("lifecycle", func(t *testing.T) {
				// 原始 session 样例保持不变，单独验证新控制端显式启用后的时序。
				server := &testkit.MockServer{Addr: "127.0.0.1:0", Configuration: true}
				if err := server.Listen(); err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				input := strings.Join([]string{
					`{"cmd":"negotiate","ipc_versions":[1]}`,
					fmt.Sprintf(`{"cmd":"spawn","id":"b","username":"Compat","game_protocol":767,"request_id":"join","addr":%q,"lifecycle_events":true}`, server.BoundAddr().String()),
					`{"cmd":"disconnect","id":"b"}`,
					`{"cmd":"quit"}`, "",
				}, "\r\n")
				events := runPipe(t, binaryPath, client, "", input, "")
				names := []string{"ready", "negotiated", "login", "connected", "disconnected", "exiting"}
				if len(events) != len(names) || server.Connections() != 1 {
					t.Fatalf("未进入世界时收到 %d 条事件，连接 %d 次", len(events), server.Connections())
				}
				for i, e := range events {
					if e.Event != names[i] || e.Terminal != (i == 4) || e.SpawnRound != 0 {
						t.Fatalf("第 %d 条生命周期事件不符 %+v", i+1, e)
					}
					if i >= 2 && i <= 4 && (e.ID != "b" || e.RequestID != "join" || e.GameProtocol != 767 || e.Generation != 1 || e.Sequence != uint64(i-1)) {
						t.Fatalf("第 %d 条事件归属或序号错误 %+v", i+1, e)
					}
				}
			})
			t.Run("invalid_json", func(t *testing.T) {
				input := "{\"cmd\":\r\n{\"cmd\":\"ping\"}\r\n{\"cmd\":\"quit\"}\r\n"
				events := runPipe(t, binaryPath, client, "", input, "")
				if len(events) != 4 || events[0].Event != "ready" || events[1].Event != "action_error" ||
					events[1].ErrorCode != "invalid_json" || events[1].Fatal || events[2].Event != "pong" ||
					events[3].Event != "exiting" || events[3].Reason != "quit" {
					t.Fatalf("坏帧后的恢复或退出顺序错误: %+v", events)
				}
			})
			t.Run("output_frame_too_large", func(t *testing.T) {
				// 输入在预算内，转义后的事件超过 2 MiB，不能向 stdout 交付半帧。
				input := "{\"cmd\":\"negotiate\",\"ipc_versions\":[1]}\n{\"cmd\":\"ping\",\"request_id\":\"" + strings.Repeat("<", 400000) + "\"}\n"
				events := runPipe(t, binaryPath, client, "", input, "output_frame_too_large")
				prefix := []string{"ready", "negotiated"}
				for i, ev := range events {
					if i >= len(prefix) || ev.Event != prefix[i] {
						t.Fatal("输出超限后交付了意外事件")
					}
				}
			})
		})
	}
}

func testSession(t *testing.T, path, client string, steps []step) {
	// 独立读取协议 763 的切槽包。只有收到第 5 槽才广播一个不同坐标的方块变化。
	slots := make(chan byte, 4)
	server := &testkit.MockServer{Addr: "127.0.0.1:0", OnServerboundFrame: func(c net.Conn, pkt []byte) {
		if len(pkt) != 3 || pkt[0] != 0x28 || pkt[1] != 0 {
			return
		}
		select {
		case slots <- pkt[2]:
		default:
		}
		switch pkt[2] {
		case 2:
			// 旧模式没有动作回执。由对端看见动作后断线，避免客户端立即关闭丢弃待写包。
			_ = c.Close()
		case 5:
			block := binary.BigEndian.AppendUint64([]byte{10, 0x0a}, 7<<38|3<<12|65)
			_, _ = c.Write(append(block, 19))
		}
	}}
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	address := server.BoundAddr().String()
	var events []ipcclient.Event
	if client == "Go" {
		events = runGo(t, path, address, steps)
	} else {
		events = runPipe(t, path, client, address, "", "")
	}
	for i, s := range steps {
		n := len(s.Want)
		if len(events) < n {
			t.Fatalf("第 %d 步缺少事件", i+1)
		}
		got := events[:n]
		events = events[n:]
		// 同批动作和遥测可交错。同一个请求的 accepted 和终态必须保持原顺序。
		want := slices.Clone(s.Want)
		if len(s.Send) > 1 {
			byRequest := func(a, b ipcclient.Event) int {
				return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Generation, b.Generation),
					cmp.Compare(a.RequestID, b.RequestID), cmp.Compare(a.SubscriptionID, b.SubscriptionID))
			}
			slices.SortStableFunc(got, byRequest)
			slices.SortStableFunc(want, byRequest)
		}
		for j, ev := range got {
			if actual := stableEvent(t, ev); !reflect.DeepEqual(actual, want[j]) {
				actualJSON, _ := json.Marshal(actual)
				wantJSON, _ := json.Marshal(want[j])
				t.Fatalf("第 %d 步事件不符\n实际 %s\n期望 %s", i+1, actualJSON, wantJSON)
			}
		}
	}
	if len(events) != 0 {
		t.Fatal("退出后仍收到事件")
	}
	for _, want := range []byte{2, 5} {
		select {
		case got := <-slots:
			if got != want {
				t.Fatalf("服务端切槽顺序错误: %d，期望 %d", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("服务端未收到切槽 %d", want)
		}
	}
}

func stableEvent(t *testing.T, ev ipcclient.Event) ipcclient.Event {
	t.Helper()
	// 构建版本、可扩展的能力清单、诊断文案和队列峰值不写死在样例中。
	if (ev.Event == "ready" || ev.Event == "negotiated") && ev.ApplicationVersion == "" {
		t.Fatal("未报告应用版本")
	}
	ev.ApplicationVersion, ev.Error = "", ""
	if ev.ErrorCode == "CONNECT_ENDED" {
		// 意外离场使用稳定错误码归因，reason 是可本地化的提示。
		ev.Reason = ""
	}
	if caps := ev.Capabilities; caps != nil {
		if caps.IPCVersion != 1 || caps.Transport != "stdio-json" || caps.GameProtocol != 763 ||
			!caps.ProtocolSupported || caps.EventStream == nil || !slices.Contains(caps.EventStream.Categories, "block_change") {
			t.Fatal("协议或订阅能力与请求不符")
		}
		for _, name := range []string{"switch_item", "dig"} {
			if !slices.ContainsFunc(caps.Actions, func(a ipcclient.CapabilityAction) bool {
				return a.Name == name && a.ProtocolSupported && a.SupportsAsync && a.Available == caps.SessionReady
			}) {
				t.Fatalf("%s 能力查询不符: %s", caps.Scope, name)
			}
		}
		ev.Capabilities = &ipcclient.Capabilities{Scope: caps.Scope, ConnectionState: caps.ConnectionState, SessionReady: caps.SessionReady}
	}
	if q := ev.Queue; q != nil {
		if q.PeakControlFrames == 0 || q.PeakTelemetry == 0 || q.Discarded != 0 {
			t.Fatalf("退出队列统计错误: %+v", q)
		}
		ev.Queue = &ipcclient.QueueStats{}
	}
	return ev
}
