package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exampleManifest() manifest {
	m := manifest{SchemaVersion: 1, Version: "v1.2.3", Revision: strings.Repeat("a", 40), GoVersion: "go1.26.2", MCProtoVersion: "v0.13.0"}
	for i, p := range targets {
		m.Assets = append(m.Assets, asset{platform: p, Size: int64(i + 1), SHA256: fmt.Sprintf("%064x", i+1), Dependencies: []dependency{{protocolModule, "v0.13.0"}}})
	}
	return m
}

func TestDistributionFiles(t *testing.T) {
	m := exampleManifest()
	raw, sums, err := m.encode()
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{
		"linux/amd64 linux/x64 mcbot-linux-amd64",
		"linux/arm64 linux/arm64 mcbot-linux-arm64",
		"windows/amd64 win32/x64 mcbot-windows-amd64.exe",
		"darwin/amd64 darwin/x64 mcbot-darwin-amd64",
		"darwin/arm64 darwin/arm64 mcbot-darwin-arm64",
	}
	if len(m.Assets) != len(expected) {
		t.Fatalf("实际资产数 %d", len(m.Assets))
	}
	var lines strings.Builder
	for i, a := range m.Assets {
		if got := a.key() + " " + a.NpmOS + "/" + a.NpmCPU + " " + a.File; got != expected[i] {
			t.Errorf("映射变更：%s", got)
		}
		fmt.Fprintf(&lines, "%064x  %s\n", i+1, a.File)
	}
	fmt.Fprintf(&lines, "%x  manifest.json\n", sha256.Sum256(raw))
	if lines.String() != string(sums) {
		t.Fatalf("校验文件不符合约定：%s", sums)
	}
}

func TestRejectInvalidManifest(t *testing.T) {
	cases := map[string]func(*manifest){
		"版本":   func(m *manifest) { m.Version = "v01.2.3" },
		"短修订":  func(m *manifest) { m.Revision = m.Revision[:7] },
		"未知格式": func(m *manifest) { m.SchemaVersion++ },
		"缺少平台": func(m *manifest) { m.Assets = m.Assets[1:] },
		"重复平台": func(m *manifest) { m.Assets[1] = m.Assets[0] },
		"未知平台": func(m *manifest) { m.Assets[0].GOARCH = "unknown" },
		"路径":   func(m *manifest) { m.Assets[0].File = "../other" },
		"重复文件": func(m *manifest) { m.Assets[0].File = m.Assets[1].File },
		"错误映射": func(m *manifest) { m.Assets[2].NpmCPU = "amd64" },
		"协议不符": func(m *manifest) { m.Assets[1].Dependencies[0].Version = "v0.12.0" },
		"缺失依赖": func(m *manifest) { m.Assets[0].Dependencies = nil },
		"长度":   func(m *manifest) { m.Assets[0].Size = 0 },
		"摘要":   func(m *manifest) { m.Assets[0].SHA256 = strings.Repeat("g", 64) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := exampleManifest()
			mutate(&m)
			if _, _, err := m.encode(); err == nil {
				t.Fatal("非法输入仍然可以生成清单")
			}
		})
	}
}

func TestVerifyMetadataBeforeOpeningAssets(t *testing.T) {
	dir := t.TempDir()
	m := exampleManifest()
	b, sums, err := m.encode()
	if err != nil {
		t.Fatal(err)
	}
	save := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(checksumsName, sums)
	for _, key := range []string{"schemaVersion", "futureField"} {
		extra := bytes.Replace(b, []byte("{"), []byte("{\""+key+"\":0,"), 1)
		if !json.Valid(extra) {
			t.Fatal("反例必须是可解析的 JSON")
		}
		save(manifestName, extra)
		if _, err := loadManifest(dir); err == nil {
			t.Fatalf("未拒绝额外字段 %s", key)
		}
	}
	save(manifestName, b)
	save(checksumsName, bytes.Repeat(sums, 2))
	if _, err := loadManifest(dir); err == nil {
		t.Fatal("未拒绝重复校验行")
	}
	save(checksumsName, sums)
	for _, tc := range []struct{ target, version, revision, want string }{
		{"linux/386", "", "", "未知平台"},
		{"", "v1.2.4", "", "指定值"},
		{"", "", strings.Repeat("b", 40), "指定值"},
		{"", "", "", "目录应仅包含"},
		{"windows/amd64", "", "", "mcbot-windows-amd64.exe"},
	} {
		if _, err := verify(dir, tc.target, tc.version, tc.revision); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("应提示 %s，得到 %v", tc.want, err)
		}
	}
	for i, p := range targets {
		name := p.File
		if i == 0 {
			name = strings.ToUpper(name)
		}
		save(name, nil)
	}
	if _, err := verify(dir, "", "", ""); err == nil || !strings.Contains(err.Error(), "非约定文件名") {
		t.Fatalf("文件名大小写不符时应在读取程序前停止，得到 %v", err)
	}
}
