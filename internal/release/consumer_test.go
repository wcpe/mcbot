package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseConsumerChannels(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"去重并保序", "npm, release, npm, go", "npm,release,go"},
		{"全部渠道", "all", "release,go,npm,github,ghcr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseConsumerChannels(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("渠道顺序错误：%v", got)
			}
		})
	}
	for _, raw := range []string{"", "unknown", "release,unknown"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := parseConsumerChannels(raw); err == nil {
				t.Fatal("未拒绝非法渠道")
			}
		})
	}
}

func TestValidateConsumerAssets(t *testing.T) {
	assets := make([]githubAssetRecord, 0, len(targets)+2)
	for _, name := range []string{manifestName, checksumsName} {
		assets = append(assets, githubAssetRecord{Name: name, Size: 1, BrowserDownloadURL: "https://example.invalid/" + name})
	}
	for _, target := range targets {
		assets = append(assets, githubAssetRecord{Name: target.File, Size: 1, BrowserDownloadURL: "https://example.invalid/" + target.File})
	}
	if err := validateConsumerAssets(assets); err != nil {
		t.Fatal(err)
	}
	missing := append([]githubAssetRecord(nil), assets...)
	missing = missing[:len(missing)-1]
	if err := validateConsumerAssets(missing); err == nil || !strings.Contains(err.Error(), "资产数量") {
		t.Fatalf("未拒绝缺少平台资产：%v", err)
	}
	duplicate := append([]githubAssetRecord(nil), assets...)
	duplicate[len(duplicate)-1] = duplicate[len(duplicate)-2]
	if err := validateConsumerAssets(duplicate); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("未拒绝重复平台资产：%v", err)
	}
}

func TestConsumerReportDoesNotContainWorkDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "report.json")
	report := consumerReport{
		SchemaVersion: 1,
		Version:       "v0.23.0",
		Revision:      strings.Repeat("a", 40),
		Channels: []consumerChannel{{
			Name: "go", Source: "https://proxy.golang.org/github.com/wcpe/mcbot/@v/v0.23.0.mod", Status: "passed",
		}},
	}
	if err := writeConsumerReport(path, report); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded consumerReport
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), dir) {
		t.Fatal("消费报告泄露了本地工作目录")
	}
	if decoded.Channels[0].Status != "passed" {
		t.Fatalf("消费结果未保留：%+v", decoded)
	}
}

func TestConsumeManagedOutput(t *testing.T) {
	t.Run("独立安装保留并行预算", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("GOMAXPROCS", "1")
		t.Setenv("GOFLAGS", "-p=16")
		env := goConsumerEnv(dir)
		cmd := exec.CommandContext(t.Context(), "go", "env", "-json", "GOFLAGS", "GOMODCACHE", "GOCACHE", "GOBIN")
		cmd.Dir, cmd.Env = dir, env
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ GOFLAGS, GOMODCACHE, GOCACHE, GOBIN string }
		if json.Unmarshal(raw, &got) != nil || got.GOFLAGS != "-modcacherw" ||
			got.GOMODCACHE != filepath.Join(dir, "modcache") || got.GOCACHE != filepath.Join(dir, "cache") ||
			got.GOBIN != filepath.Join(dir, "bin") || !slices.Contains(env, "GOMAXPROCS=1") {
			t.Fatal("Go 子进程缺少隔离缓存或并行预算")
		}
	})
	// 使用缺少摘要的镜像检查作为离线失败用例，确认失败报告与大目录的生命周期分离。
	base, reports := t.TempDir(), t.TempDir()
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, base)
	}
	t.Setenv("MC_TEST_REPORTS", reports)
	args := []string{"consume", "-version", "v0.25.0", "-revision", strings.Repeat("a", 40), "-channels", "ghcr"}
	if err := run(t.Context(), args); err == nil {
		t.Fatal("缺少摘要却成功")
	}
	items, err := os.ReadDir(base)
	if err != nil || len(items) != 0 {
		t.Fatal("临时消费目录没有回收")
	}
	raw, err := os.ReadFile(filepath.Join(reports, "consumer.json"))
	var report consumerReport
	if err != nil || json.Unmarshal(raw, &report) != nil || len(report.Channels) != 1 || report.Channels[0].Status != "failed" {
		t.Fatal("未保留失败摘要")
	}
	work := filepath.Join(base, "manual")
	target := filepath.Join(base, "report.json")
	if err := run(t.Context(), append(args, "-report", target, "-work-dir", work)); err == nil {
		t.Fatal("缺少摘要却成功")
	}
	for _, path := range []string{target, work} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("显式指定的结果或工作目录没有保留")
		}
	}
}

func TestConsumerErrorsHidePrivateDetails(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: "secret", Err: os.ErrNotExist},
		&os.LinkError{Op: "rename", Old: "secret", New: "result", Err: os.ErrPermission},
	} {
		if strings.Contains(publicConsumerError(err), "secret") {
			t.Fatal("消费报告回显了路径")
		}
	}
	for _, message := range []string{
		`命令失败 Z:\fixture\secret`,
		`命令失败 /tmp/secret`,
		`Authorization: Bearer secret`,
		`token=secret`,
	} {
		if got := publicConsumerError(assertError(message)); strings.Contains(got, "secret") {
			t.Fatal("错误信息泄露敏感内容")
		}
	}
	if got := publicConsumerError(&consumerRemoteError{status: 403}); got != "远端返回 HTTP 403" {
		t.Fatal("公开状态码被意外隐藏")
	}
}

func TestCheckConsumerIPC(t *testing.T) {
	if err := checkConsumerIPC([]byte("{\"event\":\"ready\"}\n{\"event\":\"pong\"}\n{\"event\":\"exiting\"}\n")); err != nil {
		t.Fatal(err)
	}
	if err := checkConsumerIPC([]byte("{\"event\":\"ready\"}\n")); err == nil {
		t.Fatal("未拒绝缺少 pong 的 IPC 输出")
	}
	if err := checkConsumerIPC([]byte("{\"event\":\"ready\"}\n{\"event\":\"pong\"}\n")); err == nil {
		t.Fatal("未拒绝缺少 exiting 的 IPC 输出")
	}
}

func TestConsumerFailureClass(t *testing.T) {
	if got := consumerFailureClass(&consumerRemoteError{status: 404, retryable: true}); got != "not-ready" {
		t.Fatalf("传播中的远端缺失应可重查：%s", got)
	}
	if got := consumerFailureClass(&consumerRemoteError{status: 401}); got != "permanent" {
		t.Fatalf("权限错误不应重查：%s", got)
	}
	if got := consumerFailureClass(&consumerCommandError{retryable: true}); got != "not-ready" {
		t.Fatalf("网络命令错误应可重查：%s", got)
	}
}

func TestConsumeRejectsNonEmptyWorkDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stale.txt"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	err := consume(t.Context(), consumerOptions{
		Version:    "v0.23.0",
		Revision:   strings.Repeat("a", 40),
		Channels:   "release",
		Repository: githubRepository,
		WorkDir:    dir,
	})
	if err == nil || !strings.Contains(err.Error(), "必须为空") {
		t.Fatalf("未拒绝非空消费目录：%v", err)
	}
}

func TestConsumeRejectsRegistryCredentials(t *testing.T) {
	for _, registry := range []string{
		"https://user:" + "pw" + "@example.invalid/",
		"https://example.invalid/?" + "auth" + "=placeholder",
	} {
		err := consume(t.Context(), consumerOptions{
			Version:     "v0.23.0",
			Revision:    strings.Repeat("a", 40),
			Channels:    "npm",
			Repository:  githubRepository,
			NPMRegistry: registry,
		})
		if err == nil || !strings.Contains(err.Error(), "没有凭据") {
			t.Fatalf("未拒绝含凭据的 npm 注册表 %q：%v", registry, err)
		}
	}
}

type consumerTestError string

func (e consumerTestError) Error() string { return string(e) }

func assertError(message string) error { return consumerTestError(message) }
