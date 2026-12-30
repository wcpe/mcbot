//go:build ipccompat

// Package ipccompat 用两个独立的控制端回放同一份公共 IPC 契约。
package ipccompat

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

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
	bundle := loadContract(t)
	for _, client := range []string{"Go", "Node"} {
		t.Run(client, func(t *testing.T) {
			for _, name := range sessions {
				t.Run(name, func(t *testing.T) {
					file := filepath.Join(bundle.dir, name+".json")
					steps := bundle.steps(t, file)
					address, advance := sessionPeer(t)
					if client == "Go" && !steps[len(steps)-1].EOF {
						runGo(t, binaryPath, address, steps, advance)
					} else {
						// Go SDK 的 Close 会主动发 quit。验证 EOF 时必须直接关闭输入管道。
						runStream(t, binaryPath, client, address, file, steps, advance, bundle)
					}
				})
			}
			t.Run("invalid_json", func(t *testing.T) {
				input := "{\"cmd\":\r\n{\"cmd\":\"ping\"}\r\n{\"cmd\":\"quit\"}\r\n"
				events := runPipe(t, binaryPath, client, input, "", bundle)
				if len(events) != 4 || events[0].Event != "ready" || events[1].Event != "action_error" ||
					events[1].ErrorCode != "invalid_json" || events[1].Fatal || events[2].Event != "pong" ||
					events[3].Event != "exiting" || events[3].Reason != "quit" {
					t.Fatalf("坏帧后的恢复或退出顺序错误: %+v", events)
				}
			})
			t.Run("output_frame_too_large", func(t *testing.T) {
				// 输入在预算内，转义后超过 2 MiB 的事件不能向 stdout 交付半帧。
				const start = "{\"cmd\":\"negotiate\",\"ipc_versions\":[1]}\n{\"cmd\":\"ping\",\"request_id\":\""
				const end = "\"}\n"
				const size = ipcclient.MaxEventBytes - len(`{"event":"pong","request_id":""}`)
				// 每个小于号写出时占六个字节，补齐余数后恰好命中边界。
				id := strings.Repeat("<", size/6) + strings.Repeat("x", size%6)
				events := runPipe(t, binaryPath, client, start+id+end, "", bundle)
				if len(events) != 4 || events[0].Event != "ready" || events[1].Event != "negotiated" || events[2].Event != "pong" || events[2].RequestID != id || events[3].Reason != "eof" {
					t.Fatal("恰好 2 MiB 的事件未完整交付")
				}
				events = runPipe(t, binaryPath, client, start+id+"x"+end, "output_frame_too_large", bundle)
				prefix := []string{"ready", "negotiated"}
				for i, ev := range events {
					if i >= len(prefix) || ev.Event != prefix[i] {
						t.Fatal("输出超限后交付了意外事件")
					}
				}
			})
			t.Run("framing", func(t *testing.T) { testFraming(t, binaryPath, client, bundle) })
		})
	}
}
