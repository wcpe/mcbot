package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// 不能让调用方的 Git 钩子把临时仓库的标签、索引或对象写回原工作区。
func repositoryEnv(cmd *exec.Cmd) []string {
	return slices.DeleteFunc(cmd.Environ(), func(v string) bool {
		key, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			return true
		}
		return false
	})
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = repositoryEnv(cmd)
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// 在无远端的临时仓库内模拟标签。Go 的模块版本由实际修订和标签决定，不能只靠 -X 声明。
func checkout(ctx context.Context, dir, version, revision string) error {
	root, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"-c", "protocol.file.allow=always", "fetch", "--quiet", "--depth=1", "--no-tags", root, revision},
		{"-c", "core.autocrlf=false", "checkout", "--quiet", "--detach", revision},
		{"tag", "--no-sign", version, revision},
	} {
		if _, err := git(ctx, dir, args...); err != nil {
			return err
		}
	}
	return nil
}

func compile(ctx context.Context, src, dir, version string, p platform) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-buildvcs=true", "-trimpath",
		"-ldflags=-s -w -X main.releaseVersion="+version, "-o", filepath.Join(dir, p.File), "./cmd/mcbot")
	cmd.Dir = src
	cmd.Env = append(repositoryEnv(cmd), "GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0", "GOOS="+p.GOOS, "GOARCH="+p.GOARCH)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("编译 %s: %w", p.key(), err)
	}
	return nil
}

func build(ctx context.Context, dir, version, revision string) (manifest, error) {
	var m manifest
	if !stableVersion.MatchString(version) {
		return m, fmt.Errorf("需要 vX.Y.Z 格式的版本")
	}
	head, err := git(ctx, ".", "rev-parse", "--verify", "HEAD")
	if err != nil {
		return m, err
	}
	if revision != "" && revision != head {
		return m, fmt.Errorf("目标修订与当前 HEAD 不符")
	}
	status, err := git(ctx, ".", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return m, err
	}
	if status != "" {
		return m, fmt.Errorf("工作区有未提交内容，不能打包为指定修订")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return m, err
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		return m, fmt.Errorf("产物目录已存在或不可用，拒绝覆盖")
	}
	src, err := os.MkdirTemp("", "mcbot-source-*")
	if err != nil {
		return m, err
	}
	defer os.RemoveAll(src)
	if err = checkout(ctx, src, version, head); err != nil {
		return m, err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return m, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".mcbot-dist-*")
	if err != nil {
		return m, err
	}
	defer os.RemoveAll(stage)
	m = manifest{SchemaVersion: schemaVersion, Version: version, Revision: head}
	for i, p := range targets {
		if err = compile(ctx, src, stage, version, p); err != nil {
			return m, err
		}
		a, goVersion, proto, err := inspect(stage, p, version, head)
		if err != nil {
			return m, err
		}
		if i == 0 {
			m.GoVersion = goVersion
			m.MCProtoVersion = proto
		}
		if goVersion != m.GoVersion || proto != m.MCProtoVersion {
			return m, fmt.Errorf("%s 的工具链或协议依赖与其他平台不一致", p.File)
		}
		m.Assets = append(m.Assets, a)
		fmt.Printf("已构建 %s %d 字节 %s\n", p.key(), a.Size, a.SHA256)
	}
	raw, sums, err := m.encode()
	if err != nil {
		return m, err
	}
	if err = os.WriteFile(filepath.Join(stage, manifestName), raw, 0644); err != nil {
		return m, err
	}
	if err = os.WriteFile(filepath.Join(stage, checksumsName), sums, 0644); err != nil {
		return m, err
	}
	if _, err = verify(stage, "", version, head); err != nil {
		return m, err
	}
	// 整套核验成功后再交付，后续渠道只能复用这一批文件。
	return m, os.Rename(stage, dir)
}
