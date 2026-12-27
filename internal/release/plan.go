package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type releasePlan struct {
	Version  string
	Revision string
	Existing bool
	Reason   string
}

var (
	subjectPattern = regexp.MustCompile(`(?i)^([a-z]+)(\([^)]+\))?(!?):`)
	breakingChange = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE:`)
)

// 只读取标题和破坏性变更声明，不把提交正文带入工作流输出。
func nextVersion(base, log string) (version, reason string, err error) {
	const (
		none = iota
		patch
		minor
		major
	)
	level := none
	deps, maintenance := false, false
	for msg := range strings.SplitSeq(log, "\x00") {
		msg = strings.TrimSpace(msg)
		title, _, _ := strings.Cut(msg, "\n")
		match := subjectPattern.FindStringSubmatch(title)
		if breakingChange.MatchString(msg) || match != nil && (match[3] == "!" || strings.EqualFold(match[1], "breaking")) {
			level = major
			break
		}
		if match == nil {
			continue
		}
		switch strings.ToLower(match[1]) {
		case "feat":
			level = max(level, minor)
		case "fix", "perf":
			level = max(level, patch)
		case "build", "chore":
			if strings.EqualFold(match[2], "(deps)") {
				if strings.EqualFold(match[1], "build") {
					deps = true
					level = max(level, patch)
				} else {
					maintenance = true
				}
			}
		}
	}
	if level == none {
		if maintenance {
			return "", "维护性依赖更新 chore(deps)，无交付项", nil
		}
		return "", "没有需要发布的改动", nil
	}
	reason = [...]string{"", "patch", "minor", "major"}[level]
	if level == patch && deps {
		reason += "，包含要求交付的 build(deps)"
	}
	if base == "" {
		if level == major {
			return "v1.0.0", reason + "，首次发布", nil
		}
		return "v0.1.0", reason + "，首次发布", nil
	}
	parts := strings.Split(base[1:], ".")
	index := major - level
	value, err := strconv.ParseUint(parts[index], 10, 63)
	if err != nil {
		return "", "", fmt.Errorf("无法递增基线 %s", base)
	}
	parts[index] = strconv.FormatUint(value+1, 10)
	for i := index + 1; i < len(parts); i++ {
		parts[i] = "0"
	}
	return "v" + strings.Join(parts, "."), "基线 " + base + "，" + reason, nil
}

func plan(ctx context.Context, dir, mode, requested, revision string) (releasePlan, error) {
	var p releasePlan
	switch mode {
	case "preview":
	case "publish":
		if requested != "" {
			return p, fmt.Errorf("首次发布必须自动推导版本")
		}
	case "resume":
		if requested == "" {
			return p, fmt.Errorf("恢复时必须指定原标签")
		}
	default:
		return p, fmt.Errorf("无效的发布模式")
	}
	if requested != "" && !stableVersion.MatchString(requested) {
		return p, fmt.Errorf("恢复版本必须为 vX.Y.Z")
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return p, err
	}
	if revision != "" && revision != head {
		return p, fmt.Errorf("工作流提交与检出修订不符")
	}
	shallow, err := git(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil || shallow != "false" {
		return p, fmt.Errorf("推导版本需要完整 Git 历史")
	}
	// 只认主线上的正式版。保留其他分支的标签用于检测同名冲突。
	history, err := git(ctx, dir, "rev-list", "--first-parent", head)
	if err != nil {
		return p, err
	}
	mainline := make(map[string]bool)
	for sha := range strings.Lines(history) {
		mainline[strings.TrimSpace(sha)] = true
	}
	tags, err := git(ctx, dir, "tag", "--list", "--sort=-version:refname", "--format=%(refname:strip=2) %(objectname) %(*objectname)")
	if err != nil {
		return p, err
	}
	all := make(map[string]string)
	var base, current string
	for line := range strings.Lines(tags) {
		fields := strings.Fields(line)
		if len(fields) < 2 || !stableVersion.MatchString(fields[0]) {
			continue
		}
		tag, sha := fields[0], fields[len(fields)-1]
		all[tag] = sha
		if !mainline[sha] {
			continue
		}
		if base == "" {
			base = tag
		}
		if sha == head {
			if current != "" && requested == "" {
				return p, fmt.Errorf("该提交已有多个正式标签，请明确指定恢复版本")
			}
			current = tag
		}
	}
	if requested == "" {
		requested = current
	}
	if requested != "" {
		if !mainline[all[requested]] {
			return p, fmt.Errorf("恢复标签不存在或不在主分支历史上")
		}
		return releasePlan{requested, all[requested], true, "已存在标签，仅核验并补齐缺项"}, nil
	}
	rangeSpec := head
	if base != "" {
		rangeSpec = all[base] + ".." + head
	}
	log, err := git(ctx, dir, "log", "--format=%B%x00", rangeSpec)
	if err != nil {
		return p, err
	}
	p.Revision = head
	p.Version, p.Reason, err = nextVersion(base, log)
	if _, exists := all[p.Version]; exists {
		return p, fmt.Errorf("候选标签 %s 已指向其他提交", p.Version)
	}
	return p, err
}

func packageVersion(version string) string { return strings.TrimPrefix(version, "v") }

// GitHub 输出仅包含已经验证的固定格式字段，本地运行只打印决策。
func (p releasePlan) report(mode string) error {
	fmt.Printf("模式 %s，目标 %s，%s\n", mode, p.Revision, p.Reason)
	if p.Version != "" {
		fmt.Printf("Go / GitHub Release %s，npm / GitHub Packages / GHCR %s（可选渠道由工作流选择）\n", p.Version, packageVersion(p.Version))
	}
	if path := os.Getenv("GITHUB_OUTPUT"); path != "" {
		out, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = fmt.Fprintf(out, "version=%s\nrevision=%s\nexisting=%t\n", p.Version, p.Revision, p.Existing)
		return err
	}
	return nil
}
