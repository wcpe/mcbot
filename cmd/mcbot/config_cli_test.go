package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func configResult(t *testing.T, p *processProbe, status int) configReport {
	t.Helper()
	p.wait(status, "")
	var r configReport
	if json.Unmarshal(p.out.Bytes(), &r) != nil || r.OK != (status == 0) || r.Command == "" || r.Message == "" ||
		(status != 0 && (r.Code == "" || r.At == "")) || strings.Contains(p.out.String(), "127.0.0.1") ||
		strings.Contains(p.out.String(), "DemoBot") || strings.Contains(p.out.String(), "场景 目录") {
		t.Fatal("场景结果格式错误或包含原始输入")
	}
	return r
}

func TestConfigCLI(t *testing.T) {
	bin := buildIPCTestBinary(t)
	t.Chdir(t.TempDir())
	t.Setenv("MCBOT_ONLINE_ACCESS_TOKEN", privateProbe)
	cli := func(status int, args ...string) configReport {
		t.Helper()
		return configResult(t, startProcessProbe(t, bin, append(args, "--json")...), status)
	}
	help := startProcessProbe(t, bin, "--help")
	help.wait(0, "init|validate|run|doctor")
	for _, command := range []string{"init", "validate", "run", "doctor"} {
		if !strings.Contains(cli(0, command, "--help").Message, "mcbot "+command) {
			t.Fatal("子命令帮助缺失")
		}
	}
	if r := cli(0, "doctor"); r.Source != "example" || r.Platform != runtime.GOOS+"/"+runtime.GOARCH || r.Version == "" {
		t.Fatal("空目录诊断结果错误")
	}
	cli(0, "init")
	cli(0, "validate")
	if r := cli(0, "doctor"); r.Source != "file" || r.Protocol != 763 || r.Bots != 1 || r.Steps != 3 {
		t.Fatal("未检查用户默认文件")
	}
	if err := os.Mkdir("场景 目录", 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	file := func(ext string) string { return filepath.Join("场景 目录", "本地 "+privateProbe+ext) }
	save := func(path, raw string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, ext := range []string{".yaml", ".json"} {
		path := file(ext)
		cli(0, "init", path)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Replace(raw, []byte("127.0.0.1:25565"), []byte(ln.Addr().String()), 1)
		save(path, string(data))
		if cli(2, "init", path).Code != "CONFIG_EXISTS" {
			t.Fatal("初始化冲突错误")
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, data) {
			t.Fatal("已有配置被改写")
		}
		cli(0, "validate", path)
		cli(0, "doctor", path)
	}
	bad := file(".yml")
	save(bad, strings.NewReplacer("127.0.0.1:25565", ln.Addr().String(), "slot: 2", "slot: "+privateProbe).Replace(string(exampleYAML)))
	for _, command := range []string{"validate", "doctor", "run"} {
		if r := cli(2, command, bad); !strings.Contains(r.At, "steps[1]") {
			t.Fatalf("缺失错误位置 %s", r.At)
		}
	}
	cli(2, "run", "--password="+privateProbe)
	cli(2, "validate", bad, bad)
	cli(2, "doctor", "missing.yaml")
	plain := startProcessProbe(t, bin, "validate", bad)
	plain.wait(2, "CONFIG_INVALID")
	if plain.out.Len() != 0 {
		t.Fatal("普通模式错误写入标准输出")
	}
	if err := ln.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := ln.Accept(); err == nil {
		c.Close()
		t.Fatal("离线诊断或无效配置发起连接")
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}

	// 对端独立解析 763 握手、登录和快捷栏帧。每次必须等到 EOF 才记录完整的动作序列。
	for _, ext := range []string{".yaml", ".json"} {
		p := startProcessProbe(t, bin, "run", "--json", file(ext))
		c, r := acceptConfigClient(t, ln, "DemoBot")
		spawnConfigClient(t, c)
		if slots := observedSlots(t, r); !bytes.Equal(slots, []byte{2}) {
			t.Fatalf("%s 收到的切槽序列 %v", ext, slots)
		}
		configResult(t, p, 0)
	}
	raw := strings.Replace(string(exampleJSON), "127.0.0.1:25565", ln.Addr().String(), 1)
	// 位置确认也会发送坐标包。只有看到不同于出生点的 X 才说明物理循环执行了移动。
	walk := fmt.Sprintf(`{"schemaVersion":1,"server":{"address":%q},
		"groups":[{"name":"local","usernames":["DemoBot"]}],
		"scenario":{"key":"demo","steps":[{"id":"walk","type":"move_to","x":5,"y":65,"z":0}]}}`, ln.Addr().String())
	save(file(".json"), walk)
	walker := startProcessProbe(t, bin, "run", file(".json"), "--json")
	conn, frames := acceptConfigClient(t, ln, "DemoBot")
	spawnConfigClient(t, conn)
	moved := false
	for frame := configFrame(t, frames); len(frame) != 0; frame = configFrame(t, frames) {
		if len(frame) == 34 && frame[0] == 0x15 && math.Float64frombits(binary.BigEndian.Uint64(frame[1:])) > 0 {
			moved = true
		}
	}
	configResult(t, walker, 0)
	if !moved {
		t.Fatal("最后一步 move_to 尚未发出移动包就关闭了连接")
	}
	many := strings.Replace(raw, `"DemoBot"]`, `"One","Two"]},{"name":"next","usernames":["Three"]`, 1)
	save(file(".json"), many)
	p := startProcessProbe(t, bin, "run", file(".json"), "--json")
	for _, name := range []string{"One", "Two", "Three"} {
		c, r := acceptConfigClient(t, ln, name)
		spawnConfigClient(t, c)
		if !bytes.Equal(observedSlots(t, r), []byte{2}) {
			t.Fatal("多组执行的动作错误")
		}
	}
	if configResult(t, p, 0).Bots != 3 {
		t.Fatal("分组人数错误")
	}

	save(file(".json"), strings.Replace(raw, "60000", "500", 1))
	p = startProcessProbe(t, bin, "run", file(".json"), "--json")
	_, r := acceptConfigClient(t, ln, "DemoBot")
	if result := configResult(t, p, 1); result.Code != "RUN_TIMEOUT" {
		t.Fatal(result.Code)
	}
	observedSlots(t, r)
	// 登录成功后不发位置，确保步骤超时指向实际失败的步骤。
	save(file(".json"), strings.Replace(raw, `"type": "wait_spawn"`, `"type":"wait_spawn","timeoutMs":200`, 1))
	p = startProcessProbe(t, bin, "run", file(".json"), "--json")
	peer, reader := acceptConfigClient(t, ln, "DemoBot")
	loginConfigClient(t, peer)
	if result := configResult(t, p, 1); result.Code != "CONNECT_TIMEOUT" || result.At != "$.scenario.steps[0]" {
		t.Fatal("步骤错误位置或错误码不符")
	}
	if len(observedSlots(t, reader)) != 0 {
		t.Fatal("等待首次位置失败后仍然执行了切槽")
	}
	save(file(".json"), raw)
	p = startProcessProbe(t, bin, "run", file(".json"), "--json")
	c, _ := acceptConfigClient(t, ln, "DemoBot")
	reason := []byte(`"` + privateProbe + `"`)
	if _, err := c.Write(append([]byte{byte(len(reason) + 2), 0, byte(len(reason))}, reason...)); err != nil {
		t.Fatal(err)
	}
	if configResult(t, p, 1).Code != "CONNECT_FAILED" {
		t.Fatal("拒绝登录的错误分类不符")
	}

	if runtime.GOOS != "windows" {
		for sig, status := range map[os.Signal]int{os.Interrupt: 130, syscall.SIGTERM: 143} {
			p := startProcessProbe(t, bin, "run", file(".json"), "--json")
			c, r := acceptConfigClient(t, ln, "DemoBot")
			if sig == os.Interrupt {
				spawnConfigClient(t, c)
				for {
					f := configFrame(t, r)
					if len(f) == 0 {
						t.Fatal("动作前提前断开")
					}
					if f[0] == 0x28 {
						break
					}
				}
			}
			if err := p.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if configResult(t, p, status).Code != "RUN_CANCELLED" {
				t.Fatal("中断未取消场景")
			}
			observedSlots(t, r)
		}
	}
}

func configFrame(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	n, err := binary.ReadUvarint(r)
	if err == io.EOF {
		return nil
	}
	if err != nil || n < 1 || n > 4096 {
		t.Fatalf("服务端读帧错误 %d %v", n, err)
	}
	b := make([]byte, n)
	if _, err = io.ReadFull(r, b); err != nil {
		t.Fatal(err)
	}
	return b
}

func acceptConfigClient(t *testing.T, ln *net.TCPListener, user string) (net.Conn, *bufio.Reader) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err = c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	hello, login := configFrame(t, r), configFrame(t, r)
	if !bytes.HasPrefix(hello, []byte{0, 0xfb, 5}) || !bytes.HasPrefix(login, append([]byte{0, byte(len(user))}, user...)) {
		t.Fatal("实际登录的协议或用户名顺序错误")
	}
	return c, r
}

func loginConfigClient(t *testing.T, c net.Conn) {
	t.Helper()
	login := append([]byte{24, 2}, make([]byte, 16)...)
	login = append(login, 5, 'p', 'r', 'o', 'b', 'e', 0)
	if _, err := c.Write(login); err != nil {
		t.Fatal(err)
	}
}

func spawnConfigClient(t *testing.T, c net.Conn) {
	t.Helper()
	loginConfigClient(t, c)
	pos := make([]byte, 36)
	pos[0], pos[1], pos[35] = 35, 0x3c, 42
	binary.BigEndian.PutUint64(pos[10:], math.Float64bits(65))
	if _, err := c.Write(pos); err != nil {
		t.Fatal(err)
	}
}

func observedSlots(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	var slots []byte
	for {
		f := configFrame(t, r)
		if len(f) == 0 {
			return slots
		}
		if f[0] == 0x28 {
			if len(f) != 3 || f[1] != 0 {
				t.Fatal("切换快捷栏帧错误")
			}
			slots = append(slots, f[2])
		}
	}
}
