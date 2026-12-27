//go:build standalone

// Package standalone 在独立进程中验证仓库对外可用，避免把工作区的本地模块带入发布检查。
package standalone

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
)

const protocolModule = "github.com/wcpe/mcproto"

func command(t *testing.T, dir, input, name string, args ...string) []byte {
	t.Helper()
	timeout := 5 * time.Minute
	if name != "go" {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %s 失败：%v\n%s%s", filepath.Base(name), strings.Join(args, " "), err, stderr.Bytes(), out)
	}
	if name != "go" && slices.Contains(args, "--json") && stderr.Len() > 0 {
		t.Fatalf("版本查询不应输出日志：%s", stderr.Bytes())
	}
	return out
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 模块替换不传递给消费端，即使本地碰巧存在对应目录，也不能作为独立构建依据。
func checkManifest(data []byte) (string, error) {
	var mod struct {
		Require []debug.Module
		Replace []struct{ Old, New debug.Module }
	}
	if err := json.Unmarshal(data, &mod); err != nil {
		return "", err
	}
	for _, r := range mod.Replace {
		if r.New.Version == "" {
			return "", fmt.Errorf("%s 使用本地 replace，无法独立构建", r.Old.Path)
		}
	}
	for _, r := range mod.Require {
		if r.Path == protocolModule && r.Version != "" {
			return r.Version, nil
		}
	}
	return "", fmt.Errorf("未锁定 %s", protocolModule)
}

func protocolVersion(t *testing.T, binary string) string {
	t.Helper()
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range info.Deps {
		if dep.Path == protocolModule && dep.Replace == nil {
			return dep.Version
		}
	}
	t.Fatalf("二进制缺少 %s 或实际使用了替换模块", protocolModule)
	return ""
}

// TestStandalone 单独使用构建标签，内部的全量测试不继承该标签，避免递归执行。
func TestStandalone(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root := filepath.Join("..", "..")
	tmp := t.TempDir()
	goCmd := func(args ...string) []byte { return command(t, root, "", "go", args...) }
	want, err := checkManifest(goCmd("mod", "edit", "-json"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows 检出可能使用 CRLF。仅在副本归一化换行，保留真实的依赖差异。
	for _, name := range []string{"go.mod", "go.sum"} {
		raw := readFile(t, filepath.Join(root, name))
		writeFile(t, filepath.Join(tmp, name), bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
	}
	modfile := "-modfile=" + filepath.Join(tmp, "go.mod")
	goCmd("mod", "tidy", "-diff", modfile)
	goCmd("mod", "verify", modfile)
	if got := strings.TrimSpace(string(goCmd("list", "-mod=readonly", "-m", "-f", "{{.Version}}", protocolModule))); got != want {
		t.Fatalf("%s 声明 %s，实际选择 %s", protocolModule, want, got)
	}
	t.Logf("独立模块校验通过，mcproto %s", want)
	bin := filepath.Join(tmp, "mcbot"+strings.TrimSpace(string(goCmd("env", "GOEXE"))))
	goCmd("build", "-mod=readonly", "-trimpath", "-o", bin, "./cmd/mcbot")
	t.Run("CLI", func(t *testing.T) { checkCLI(t, bin, want, "development", "dev") })
	t.Run("SDK", func(t *testing.T) { checkConsumer(t, root, want) })
	t.Log(string(goCmd("test", "-mod=readonly", "-count=1", "./...")))
	goCmd("vet", "-mod=readonly", "./...")
}

func checkCLI(t *testing.T, bin, wantProto, wantBuild, wantVersion string) {
	t.Helper()
	dir := t.TempDir()
	if got := protocolVersion(t, bin); got != wantProto {
		t.Fatalf("二进制 mcproto %s，期望 %s", got, wantProto)
	}
	var version struct {
		Version, Build, MCProtoVersion, GOOS, GOARCH string
		MCProtoReplaced                              bool
		IPC                                          struct {
			Version, WorkerVersion string
			WorkerFeatures         []string
		}
	}
	report := command(t, dir, "", bin, "version", "--json")
	if err := json.Unmarshal(report, &version); err != nil || version.Version != wantVersion || version.Build != wantBuild ||
		version.MCProtoVersion != wantProto || version.MCProtoReplaced || version.GOOS != runtime.GOOS || version.GOARCH != runtime.GOARCH ||
		version.IPC.Version != ipcclient.ProtocolVersionName {
		t.Fatalf("版本查询与独立构建不符：%s，错误 %v", report, err)
	}
	if !bytes.Equal(report, command(t, dir, "", bin, "--version", "--json")) {
		t.Fatal("两个版本查询入口的 JSON 不一致")
	}
	if out := command(t, dir, "", bin, "--version"); !bytes.HasPrefix(out, []byte("mcbot "+wantVersion+" ")) || !bytes.Contains(out, []byte("mcproto "+wantProto)) {
		t.Fatalf("版本文本错误：%s", out)
	}
	// 普通选项值与版本子命令同名时仍应启动 IPC。
	out := command(t, dir, "{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n", bin, "-prefix", "version", "-ipc")
	events := json.NewDecoder(bytes.NewReader(out))
	for _, want := range []string{"ready", "pong"} {
		var e struct{ Event string }
		if err := events.Decode(&e); err != nil || e.Event != want {
			t.Fatalf("普通 IPC 期望 %s，收到 %q，错误 %v", want, out, err)
		}
	}
	var worker struct {
		Evt                   string
		WorkerEpochGeneration int
		BotWorkerVersion      string
		Features              []string
	}
	out = command(t, dir, "", bin, "--worker-epoch-generation=7")
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&worker); err != nil || worker.Evt != "worker-ready" || worker.WorkerEpochGeneration != 7 {
		t.Fatalf("Worker 启动握手不符：%q，错误 %v", out, err)
	}
	if worker.BotWorkerVersion == "" || worker.BotWorkerVersion != version.IPC.WorkerVersion || !slices.Equal(worker.Features, version.IPC.WorkerFeatures) {
		t.Fatal("版本输出与 Worker 实际握手能力不一致")
	}
}

// TestRejectLocalReplace 确认工作区外的路径不会被当作已发布依赖。
func TestRejectLocalReplace(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), []byte("module example.org/fixture\nrequire "+protocolModule+" v0.0.0\nreplace "+protocolModule+" => ../missing\n"))
	_, err := checkManifest(command(t, dir, "", "go", "mod", "edit", "-json"))
	if err == nil || !strings.Contains(err.Error(), protocolModule) {
		t.Fatalf("应明确指出本地替换模块，实际返回 %v", err)
	}
}
