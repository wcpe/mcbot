package main

import (
	"bytes"
	"encoding/json"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

func TestDescribeVersion(t *testing.T) {
	const tag = "v0.0.0"
	const revision = "0123456789abcdef0123456789abcdef01234567"
	build := func() *debug.BuildInfo {
		return &debug.BuildInfo{
			Main:     debug.Module{Path: "github.com/wcpe/mcbot", Version: tag},
			Deps:     []*debug.Module{{Path: "github.com/wcpe/mcproto", Version: "v0.13.0"}},
			Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: "false"}},
		}
	}
	info := build()
	v := describeVersion(info, tag)
	if v.Version != tag || v.Build != "release" || v.Revision != revision || v.Modified == nil || *v.Modified || v.MCProtoVersion != "v0.13.0" || v.MCProtoReplaced {
		t.Fatalf("发布构建信息不符：%+v", v)
	}
	if v.GOOS != runtime.GOOS || v.GOARCH != runtime.GOARCH || v.IPC.Version != "unversioned" || v.IPC.WorkerVersion != botWorkerVersion || !slices.Equal(v.IPC.WorkerFeatures, workerFeatures()) {
		t.Fatalf("平台或控制接口与当前运行时不符：%+v", v)
	}
	for _, marker := range []string{"", "v0.0.1"} {
		if got := describeVersion(info, marker); got.Version != "dev" || got.Build != "development" || got.ModuleVersion != tag {
			t.Fatalf("本地检出或标记不匹配不能冒充发布：%+v", got)
		}
	}
	info.Settings[1].Value = "true"
	if got := describeVersion(info, tag); got.Version != "dev" || got.Modified == nil || !*got.Modified {
		t.Fatalf("工作区有改动时应报告开发构建：%+v", got)
	}
	info.Settings = nil
	info.Main.Sum = "h1:fixture"
	if got := describeVersion(info, ""); got.Build != "module" || got.Version != tag || got.Modified != nil || got.Revision != "unknown" {
		t.Fatalf("模块安装不应虚构 Git 信息：%+v", got)
	}
	info.Deps = nil
	if got := describeVersion(info, tag); got.MCProtoVersion != "unknown" || got.Version != "dev" {
		t.Fatalf("依赖信息缺失时不能声称正式版本：%+v", got)
	}
	if got := describeVersion(nil, tag); got.Version != "dev" || got.Revision != "unknown" || got.ModuleVersion != "unknown" || got.MCProtoVersion != "unknown" || got.Modified != nil {
		t.Fatalf("缺少构建信息的默认值不稳定：%+v", got)
	}
}

func TestVersionReplacements(t *testing.T) {
	const private = "../private-workspace"
	for _, tc := range []struct {
		version string
		replace *debug.Module
		want    string
	}{
		{"(devel)", nil, "local"},
		{"v0.12.0", &debug.Module{Path: private}, "local"},
		{"v0.12.0", &debug.Module{Path: private, Version: "(devel)"}, "local"},
		{"v0.12.0", &debug.Module{Path: "example.org/fork", Version: "v0.13.0"}, "v0.13.0"},
		{private, nil, "unknown"},
	} {
		info := &debug.BuildInfo{
			Main:     debug.Module{Path: "github.com/wcpe/mcbot", Version: "v0.0.0", Sum: "h1:fixture"},
			Deps:     []*debug.Module{{Path: "github.com/wcpe/mcproto", Version: tc.version, Replace: tc.replace}},
			Settings: []debug.BuildSetting{{Key: "-ldflags", Value: private}, {Key: "vcs.revision", Value: private}},
		}
		v := describeVersion(info, "v0.0.0")
		out, err := json.Marshal(v)
		if err != nil || bytes.Contains(out, []byte("private-workspace")) || v.MCProtoVersion != tc.want || v.MCProtoReplaced != (tc.replace != nil) || v.Version != "dev" {
			t.Errorf("替换版本错误或泄露了构建路径：%s，错误 %v", out, err)
		}
	}
}

func TestVersionOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	if runVersion(nil, &out, &errOut) != 0 || errOut.Len() != 0 || !strings.HasPrefix(out.String(), "mcbot ") || !strings.Contains(out.String(), "mcproto ") {
		t.Fatalf("文本输出异常：%q %q", out.String(), errOut.String())
	}
	out.Reset()
	if runVersion([]string{"--json"}, &out, &errOut) != 0 || !json.Valid(out.Bytes()) || errOut.Len() != 0 {
		t.Fatalf("JSON 不能独立解析：%q %q", out.String(), errOut.String())
	}
	for _, args := range [][]string{
		{"version", "-ipc"},
		{"--version", "--json", "extra"},
		{"version", "--worker-epoch-generation=7"},
		{"--worker-epoch-generation=7", "--version"},
		{"--worker-epoch-generation=7", "version"},
		{"-ipc", "version", "--json"},
		{"-ipc", "--", "version"},
	} {
		if code := runCLI(args); code != 2 {
			t.Errorf("版本与其他模式混用应返回 2：%v 返回 %d", args, code)
		}
	}
}
