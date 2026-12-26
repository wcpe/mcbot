package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionPolicy(t *testing.T) {
	for _, tt := range []struct{ base, log, version, reason string }{
		{"", "fix: 修复初版", "v0.1.0", "首次"},
		{"", "docs: 只有说明", "", "没有"},
		{"v0.9.1", "feat(api)!: 改变接口", "v1.0.0", "major"},
		{"v1.9.9", "docs: 说明\n\nBREAKING CHANGE: 调整接口", "v2.0.0", "major"},
		{"v1.9.9", "fix: 修正\x00feat(cli): 新能力\x00perf: 加速", "v1.10.0", "minor"},
		{"v1.9.9", "perf: 加速", "v1.9.10", "patch"},
		{"v1.9.9", "build(deps): 升级协议库", "v1.9.10", "build(deps)"},
		{"v1.9.9", "chore(deps): 维护", "", "chore(deps)"},
		{"v1.9.9", "fixture: 标题\x00test: 示例 feat!: 不应触发\x00docs: 说明", "", "没有"},
	} {
		got, reason, err := nextVersion(tt.base, tt.log)
		if err != nil || got != tt.version || !strings.Contains(reason, tt.reason) {
			t.Errorf("%q + %q 得到 %s，%s，%v", tt.base, tt.log, got, reason, err)
		}
	}
}

// 临时仓库只有本地文件和独立身份，整个测试不配置远端。
func fixtureRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		out, err := git(t.Context(), dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@localhost")
	return dir, run
}

func TestPlanInRepository(t *testing.T) {
	dir, run := fixtureRepo(t)
	run("commit", "--allow-empty", "-qm", "feat: 初版")
	first := run("rev-parse", "HEAD")
	run("tag", "v0.9.9")
	run("commit", "--allow-empty", "-qm", "feat: 增加兼容能力")
	run("tag", "v0.10.0")
	run("commit", "--allow-empty", "-qm", "build(deps): 交付协议库升级")
	run("tag", "v9.0.0-rc.1")
	head := run("rev-parse", "HEAD")
	check := func(mode, requested, want, revision string, existing bool) {
		t.Helper()
		got, err := plan(t.Context(), dir, mode, requested, head)
		if err != nil || got.Version != want || got.Revision != revision || got.Existing != existing {
			t.Fatalf("规划 %s %s 得到 %+v，%v", mode, requested, got, err)
		}
	}
	check("preview", "", "v0.10.1", head, false)
	check("publish", "", "v0.10.1", head, false)
	check("resume", "v0.9.9", "v0.9.9", first, true)
	for _, bad := range [][3]string{
		{"preview", "", first}, {"publish", "v2.0.0", head}, {"resume", "", head},
		{"resume", "v9.0.0-rc.1", head}, {"resume", "v2.0.0", head}, {"other", "", head},
	} {
		if _, err := plan(t.Context(), dir, bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("不应接受 %v", bad)
		}
	}
	run("switch", "-qc", "other", first)
	run("commit", "--allow-empty", "-qm", "fix: 分支修复")
	run("tag", "v0.10.1")
	run("switch", "-q", "main")
	for _, req := range []string{"", "v0.10.1"} {
		if _, err := plan(t.Context(), dir, "preview", req, head); err == nil {
			t.Fatalf("未拒绝其他分支的冲突标签 %s", req)
		}
	}
	run("tag", "v0.11.0")
	check("publish", "", "v0.11.0", head, true)
	run("tag", "v0.11.1")
	if _, err := plan(t.Context(), dir, "publish", "", head); err == nil {
		t.Fatal("标签不唯一时不应自动选择")
	}
	check("resume", "v0.11.0", "v0.11.0", head, true)
	if run("remote") != "" || run("status", "--porcelain") != "" {
		t.Fatal("规划修改了仓库")
	}
}

func TestPlanOutputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output")
	t.Setenv("GITHUB_OUTPUT", path)
	p := releasePlan{Version: "v1.0.0", Revision: strings.Repeat("a", 40)}
	if err := p.report("preview"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "version=v1.0.0\nrevision="+p.Revision+"\nexisting=false\n" {
		t.Fatalf("意外的工作流输出 %q %v", data, err)
	}
}

func TestFailedBuildDoesNotTag(t *testing.T) {
	foreign := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(foreign, "git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(foreign, "index"))
	dir, run := fixtureRepo(t)
	t.Chdir(dir)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "mcbot"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"go.mod":            "module " + appModule + "\n\ngo 1.26.2\n",
		"cmd/mcbot/main.go": "package main\nfunc main() { missingSymbol() }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "go.mod", "cmd")
	run("commit", "-qm", "fix: 编译失败演练")
	head := run("rev-parse", "HEAD")
	if _, err := build(t.Context(), "dist", "v1.0.0", head); err == nil || !strings.Contains(err.Error(), "编译 linux/amd64") {
		t.Fatalf("未在编译阶段终止 %v", err)
	}
	if _, err := os.Stat("dist"); !os.IsNotExist(err) || run("tag", "--list") != "" || run("status", "--porcelain") != "" {
		t.Fatal("失败后留下了产物、标签或工作区改动")
	}
	if entries, err := os.ReadDir(foreign); err != nil || len(entries) > 0 {
		t.Fatal("构建污染了调用者的 Git 目录或索引")
	}
}
