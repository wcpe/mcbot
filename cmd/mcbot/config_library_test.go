package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeScenarioFixture(t *testing.T, path, doc string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
}

func composeFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "本地 组合")
	for _, file := range []string{"entry.yaml", "shared/actions.yaml", "shared/profiles.json"} {
		raw, err := os.ReadFile(filepath.Join("testdata/compose", file))
		if err != nil {
			t.Fatal(err)
		}
		writeScenarioFixture(t, filepath.Join(dir, file), string(raw))
	}
	return filepath.Join(dir, "entry.yaml")
}

func TestComposeGroupScopes(t *testing.T) {
	path := composeFixture(t)
	plan, problem := loadConfig(path)
	if problem != nil {
		t.Fatal(problem)
	}
	t.Chdir(t.TempDir())
	again, problem := loadConfig(path)
	if problem != nil || !reflect.DeepEqual(plan, again) {
		t.Fatalf("切换工作目录后结果变化: %v", problem)
	}
	if len(plan.Groups) != 2 || plan.Protocol != 763 {
		t.Fatal("分组或游戏版本错误")
	}
	for i, g := range plan.Groups {
		s := g.Scenario.Steps
		if len(s) != 3 || s[1].ID != "demo.select.hotbar" || string(s[1].Args) != fmt.Sprintf(`{"slot":%d}`, []int{5, 2}[i]) {
			t.Fatalf("第 %d 组展开错误", i)
		}
	}
	if p := plan.Groups[0].Profile; p == nil || p.Loader != "forge" || !slices.Equal(p.Channels, []string{"demo:events"}) || plan.Groups[1].Profile != nil {
		t.Fatal("组画像互相污染")
	}
	forced, problem := loadConfigWithOptions(path, fileOptions{profile: "plain", values: map[string]string{"slot": "7", "protocol": "767"}})
	if problem != nil || forced.Protocol != 767 {
		t.Fatalf("显式覆盖失败 %v", problem)
	}
	for _, g := range forced.Groups {
		if string(g.Scenario.Steps[1].Args) != `{"slot":7}` || g.Profile != nil {
			t.Fatal("命令行覆盖优先级错误")
		}
	}
	if _, problem := loadConfigWithOptions(path, fileOptions{values: map[string]string{"slot": "9"}}); problem == nil || !strings.Contains(problem.At, "include[0].fragments[1].steps[0].slot") {
		t.Fatalf("展开后非法数值未定位片段: %v", problem)
	}
}

func TestComposePreflight(t *testing.T) {
	t.Setenv("MCBOT_VAR_MISSING_TEST", "")
	path := composeFixture(t)
	dir := filepath.Dir(path)
	base, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeScenarioFixture(t, filepath.Join(dir, "..", "outside.yaml"), "schemaVersion: 1\nlibrary: true")
	writeScenarioFixture(t, filepath.Join(dir, "loop.yml"), "schemaVersion: 1\nlibrary: true\ninclude: [entry.yaml]")
	for i := 0; i < 9; i++ {
		writeScenarioFixture(t, filepath.Join(dir, fmt.Sprintf("level%d.yaml", i)), fmt.Sprintf("schemaVersion: 1\nlibrary: true\ninclude: [level%d.yaml]", i+1))
	}
	for _, tc := range []struct{ from, to, at string }{
		{"shared/actions.yaml", "../outside.yaml", "include[0]"},
		{"shared/actions.yaml", "https://example.invalid/library.yaml", "include[0]"},
		{"shared/actions.yaml", "missing.yaml", "include[0]"},
		{"shared/actions.yaml", "loop.yml", "include[0].include[0]"},
		{"shared/actions.yaml", "level0.yaml", "include[0].include[0]"},
		{"shared/actions.yaml", "shared/actions.yaml, shared/profiles.json", "profiles[0]"},
		{"profile: plain", "profile: missing", "profile"},
		{"use: shared", "use: missing", "steps[0].use"},
		{"use: shared", "use: again}\nfragments: [{name: again, steps: [{id: again, use: again}]}] #", "fragments[0].steps[0].use"},
		{"{{protocol}}", "{{missing}}", "server.protocol"},
		{"127.0.0.1:25565", "{{protocol}}", "server.address"},
		{"slot: 5", "slot: 10", "steps[0].slot"},
		{"slot: 5", "slot: {env: MCBOT_ONLINE_ACCESS_TOKEN}", "vars"},
		{"slot: 5", "slot: {env: MCBOT_VAR_MISSING_TEST}", "vars"},
	} {
		writeScenarioFixture(t, path, strings.Replace(string(base), tc.from, tc.to, 1))
		if p, e := loadConfig(path); p != nil || e == nil || !strings.Contains(e.At, tc.at) || strings.Contains(e.Error(), dir) {
			t.Errorf("位置 %s 预期 %s，得到 %v", tc.to, tc.at, e)
		}
	}
	link := filepath.Join(dir, "alias.yaml")
	if os.Symlink(filepath.Join(dir, "..", "outside.yaml"), link) == nil {
		writeScenarioFixture(t, path, strings.Replace(string(base), "shared/actions.yaml", "alias.yaml", 1))
		if _, e := loadConfig(path); e == nil || e.At != "$.include[0]" {
			t.Fatal("未拒绝越界链接")
		}
	}
}

func TestComposeEnvironment(t *testing.T) {
	base := configSample(t, ".yaml")
	t.Setenv("MCBOT_VAR_DEMO", privateProbe)
	raw := strings.Replace(base, "schemaVersion: 1", "schemaVersion: 1\nvars: {demo: {env: MCBOT_VAR_DEMO}}", 1)
	raw = strings.Replace(raw, "type: switch_item\n      slot: 2", `type: send_command
      command: "/check {{demo}}"`, 1)
	plan, e := parseConfig([]byte(raw), ".yaml")
	if e != nil || plan.Groups[0].Scenario.Steps[1].Command != "/check "+privateProbe {
		t.Fatalf("受控变量错误 %v", e)
	}
	path := filepath.Join(t.TempDir(), "test.yaml")
	writeScenarioFixture(t, path, raw)
	for _, args := range [][]string{{"validate", path, "--json"}, {"doctor", path, "--json"}, {"validate", path, "--set", "demo=" + privateProbe, "--json"}, {"validate", path, "--set", "bad=" + privateProbe, "--json"}} {
		var out bytes.Buffer
		code := (&processControl{}).runConfigCLI(args[0], args[1:], &out, &out)
		if (code == 0) != (len(args) == 3) || strings.Contains(out.String(), privateProbe) {
			t.Fatal("诊断泄露或错误覆盖环境变量")
		}
	}
}

func TestComposeBoundedExpansion(t *testing.T) {
	path := composeFixture(t)
	entry, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var calls strings.Builder
	for i := 0; i < 34; i++ {
		fmt.Fprintf(&calls, "    - {id: call%d, use: shared}\n", i)
	}
	writeScenarioFixture(t, path, strings.Replace(string(entry), "    - {id: demo, use: shared}", calls.String(), 1))
	if _, e := loadConfig(path); e == nil || !strings.Contains(e.Message, "100") {
		t.Fatalf("重复片段未受步骤预算约束 %v", e)
	}
	writeScenarioFixture(t, path, strings.Replace(string(entry), "shared/actions.yaml", "shared/large.yaml", 1))
	writeScenarioFixture(t, filepath.Join(filepath.Dir(path), "shared", "large.yaml"), strings.Repeat(" ", maxConfigSize))
	if _, e := loadConfig(path); e == nil || !strings.Contains(e.Message, "1 MiB") {
		t.Fatalf("引用合计预算无效 %v", e)
	}
}

func TestComposeUnusedReferences(t *testing.T) {
	entry := composeFixture(t)
	raw, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"absent", "unused"} {
		// 公共片段尚未被主场景调用，嵌套在条件和并行中的引用也应定位到定义处。
		doc := string(raw) + fmt.Sprintf(`
fragments:
  - name: unused
    steps:
      - id: check
        type: if
        when: {spawned: true}
        then: [{id: pause, type: wait, durationMs: 1}]
        else:
          - id: both
            type: parallel
            branches:
              - [{id: nested, type: sequence, steps: [{id: ref, use: %s}]}]
              - [{id: pause, type: wait, durationMs: 1}]
`, ref)
		writeScenarioFixture(t, entry, doc)
		if _, e := loadConfig(entry); e == nil || e.At != "$.fragments[0].steps[0].else[0].branches[0][0].steps[0].use" {
			t.Errorf("公共片段引用未定位: %v", e)
		}
	}
	// 先检查短链，再复用短链构成更长的引用。缓存命中也不能绕过深度上限。
	var chain strings.Builder
	chain.WriteString("\nfragments:\n  - {name: f0, steps: [{id: pause, type: wait, durationMs: 1}]}\n")
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&chain, "  - {name: f%d, steps: [{id: ref, use: f%d}]}\n", i, i-1)
	}
	doc := string(raw) + chain.String()
	writeScenarioFixture(t, entry, doc)
	if _, e := loadConfig(entry); e == nil || !strings.Contains(e.Message, "8 层") {
		t.Fatalf("没有拒绝 9 层引用 %v", e)
	}
	writeScenarioFixture(t, entry, doc[:strings.LastIndex(doc, "  - {name: f8")])
	if _, e := loadConfig(entry); e != nil {
		t.Fatalf("误拒 8 层引用 %v", e)
	}
}

func TestGroupProfileWire(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	path := composeFixture(t)
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeScenarioFixture(t, path, strings.Replace(string(doc), "127.0.0.1:25565", ln.Addr().String(), 1))
	plan, problem := loadConfig(path)
	if problem != nil {
		t.Fatal(problem)
	}
	done := make(chan *configError, 1)
	go func() { done <- plan.execute(t.Context(), nil) }()
	for i, name := range []string{"DemoBot", "DemoPlain"} {
		deadline := time.Now().Add(6 * time.Second)
		if err := ln.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		c, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(c)
		hello, login := configFrame(t, reader), configFrame(t, reader)
		if bytes.Contains(hello, []byte("\x00FML3\x00")) != (i == 0) || !bytes.HasPrefix(login, append([]byte{0, byte(len(name))}, name...)) {
			t.Fatal("登录身份或握手标记错误")
		}
		spawnConfigClient(t, c)
		var brand string
		var channels []string
		var slots []byte
		for f := configFrame(t, reader); len(f) > 0; f = configFrame(t, reader) {
			switch f[0] {
			case 0x0d:
				f = f[1:]
				if bytes.HasPrefix(f, []byte("\x0fminecraft:brand")) {
					brand = string(f[16:])
				}
				if bytes.HasPrefix(f, []byte("\x12minecraft:register")) {
					channels = strings.Split(string(f[19:]), "\x00")
				}
			case 0x28:
				if len(f) != 3 || binary.BigEndian.Uint16(f[1:]) > 8 {
					t.Fatal("切槽帧无效")
				}
				slots = append(slots, f[2])
			}
		}
		if len(slots) != 1 || slots[0] != []byte{5, 2}[i] {
			t.Fatalf("第 %d 组服务端槽位错误", i)
		}
		if i == 0 && (brand != "\x05forge" || !slices.Contains(channels, "demo:events") || !slices.Contains(channels, "fml:handshake")) {
			t.Fatal("缺少 Forge 品牌或通道")
		}
		if i == 1 && (brand != "" || len(channels) > 0) {
			t.Fatal("原版连接携带了模组画像")
		}
	}
	if problem := <-done; problem != nil {
		t.Fatal(problem)
	}
}
