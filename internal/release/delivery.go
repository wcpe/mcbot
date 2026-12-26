package main

import (
	"context"
	"fmt"
	"os"
	"strings"
)

type releaseFile struct {
	Name   string
	Size   int64
	SHA256 string
}

// 元数据也参与恢复判定。清单优先上传，以便在中断后核对整个版本。
func releaseFiles(m manifest) ([]releaseFile, error) {
	raw, sums, err := m.encode()
	if err != nil {
		return nil, err
	}
	files := []releaseFile{
		{manifestName, int64(len(raw)), hashBytes(raw)},
		{checksumsName, int64(len(sums)), hashBytes(sums)},
	}
	for _, a := range m.Assets {
		files = append(files, releaseFile{a.File, a.Size, a.SHA256})
	}
	return files, nil
}

type inventory struct {
	Revision  string
	Files     []releaseFile
	Published bool
}

// 每个渠道先报告同版已有内容，只接收缺失项。完成后必须重新读取远端。
type channel struct {
	name, version string
	files         []releaseFile
	read          func(context.Context) (inventory, error)
	write         func(context.Context, []releaseFile) error
}

func missing(want []releaseFile, got inventory, revision string) ([]releaseFile, error) {
	if got.Revision != revision && (got.Revision != "" || got.Published || len(got.Files) != 0) {
		return nil, fmt.Errorf("已有版本的提交不符或无法确定")
	}
	expected := make(map[string]releaseFile)
	for _, f := range want {
		if f.Name == "" || f.Size <= 0 || !digestPattern.MatchString(f.SHA256) || expected[f.Name].Name != "" {
			return nil, fmt.Errorf("候选文件清单无效或重复")
		}
		expected[f.Name] = f
	}
	for _, f := range got.Files {
		match, ok := expected[f.Name]
		if !ok {
			return nil, fmt.Errorf("渠道中有未知或重复文件")
		}
		if match != f {
			return nil, fmt.Errorf("%s 的长度或 SHA-256 不符，拒绝覆盖", f.Name)
		}
		delete(expected, f.Name)
	}
	var pending []releaseFile
	for _, f := range want {
		if _, ok := expected[f.Name]; ok {
			pending = append(pending, f)
		}
	}
	return pending, nil
}

func (ch channel) check(ctx context.Context, revision string) ([]releaseFile, bool, error) {
	state, err := ch.read(ctx)
	if err != nil {
		return nil, false, err
	}
	pending, err := missing(ch.files, state, revision)
	return pending, state.Published && len(pending) == 0, err
}

// 任一渠道在预检时发现冲突，所有渠道都保持原样。写入中断后重复调用只补缺项。
func reconcile(ctx context.Context, revision string, preview bool, channels ...channel) error {
	todo := make([][]releaseFile, len(channels))
	for i, ch := range channels {
		pending, done, err := ch.check(ctx, revision)
		if err != nil {
			return fmt.Errorf("%s %s 预检失败: %w", ch.name, ch.version, err)
		}
		if done {
			fmt.Printf("- %s %s 已完整且摘要一致，跳过\n", ch.name, ch.version)
			continue
		}
		// 空切片表示文件已齐，只需完成草稿发布。nil 表示无需操作。
		todo[i] = append([]releaseFile{}, pending...)
		fmt.Printf("- %s %s 待补 %d 项，完成后复核渠道状态\n", ch.name, ch.version, len(pending))
		for _, f := range pending {
			fmt.Printf("  - %s SHA-256 %s\n", f.Name, f.SHA256)
		}
	}
	if preview {
		fmt.Println("- 预演结束，未写入。只读权限可能看不到草稿，正式执行会重新核对。")
		return nil
	}
	for i, ch := range channels {
		if todo[i] == nil {
			continue
		}
		if err := ch.write(ctx, todo[i]); err != nil {
			return fmt.Errorf("%s %s 写入中断: %w", ch.name, ch.version, err)
		}
		_, done, err := ch.check(ctx, revision)
		if err != nil {
			return fmt.Errorf("%s %s 复核失败: %w", ch.name, ch.version, err)
		}
		if !done {
			return fmt.Errorf("%s %s 复核未完成", ch.name, ch.version)
		}
		fmt.Printf("- %s %s 已补齐并复核\n", ch.name, ch.version)
	}
	return nil
}

func deliver(ctx context.Context, dir, mode string, p releasePlan) error {
	head := os.Getenv("GITHUB_SHA")
	if os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || os.Getenv("GITHUB_REF") != "refs/heads/main" ||
		os.Getenv("GITHUB_REPOSITORY") != strings.TrimPrefix(appModule, "github.com/") || !fullRevision.MatchString(head) {
		return fmt.Errorf("只允许从源仓库 main 的手动工作流执行")
	}
	if !fullRevision.MatchString(p.Revision) || !stableVersion.MatchString(p.Version) ||
		(mode != "publish" && mode != "resume" && mode != "preview") ||
		(mode == "resume" && !p.Existing) || (p.Revision != head && (mode == "publish" || !p.Existing)) {
		return fmt.Errorf("发布模式与锁定的版本或提交不符")
	}
	m, err := verify(dir, "", p.Version, p.Revision)
	if err != nil {
		return err
	}
	files, err := releaseFiles(m)
	if err != nil {
		return err
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		return fmt.Errorf("缺少本次工作流身份")
	}
	fmt.Printf("- 提交 %s，清单 SHA-256 %s，mcproto %s，%s\n", m.Revision, files[0].SHA256, m.MCProtoVersion, m.GoVersion)
	gh := newGitHub(token, dir, head, p, files)
	return reconcile(ctx, m.Revision, mode == "preview", gh.channel())
}
