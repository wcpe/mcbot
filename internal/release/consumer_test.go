package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestConsumerErrorsHidePrivateDetails(t *testing.T) {
	for _, message := range []string{
		`命令失败 C:\Users\Admin\secret`,
		`Authorization: Bearer secret`,
		`token=secret`,
	} {
		if got := publicConsumerError(assertError(message)); strings.Contains(got, "secret") {
			t.Fatalf("错误信息泄露敏感内容：%q", got)
		}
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
