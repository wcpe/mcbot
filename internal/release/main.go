// 命令 release 用于构建、离线核验和手动发布 mcbot 发行文件，仅依赖 Go 标准库。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法：release plan|build|verify|smoke|deliver|consume [参数]")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := fs.String("dir", "dist", "发行目录")
	version := fs.String("version", "", "应用版本 vX.Y.Z")
	revision := fs.String("revision", "", "完整提交号")
	var mode string
	if args[0] == "plan" || args[0] == "deliver" {
		fs.StringVar(&mode, "mode", "preview", "preview 预演、publish 发布或 resume 恢复")
	}
	var existing bool
	if args[0] == "deliver" {
		fs.BoolVar(&existing, "existing", false, "规划时已存在该标签")
	}
	var target string
	if args[0] == "verify" || args[0] == "smoke" {
		fs.StringVar(&target, "target", "", "仅校验指定的 GOOS/GOARCH，默认校验全部文件")
	}
	var channels, repository, previous, report, workDir, npmRegistry, ghcrDigest string
	if args[0] == "consume" {
		fs.StringVar(&channels, "channels", "release,go,npm", "要验证的渠道，支持 release,go,npm,github,ghcr,all")
		fs.StringVar(&repository, "repository", githubRepository, "GitHub 仓库 owner/name")
		fs.StringVar(&previous, "previous", "", "用于回退验收的旧版本 vX.Y.Z")
		fs.StringVar(&report, "report", "", "结构化结果文件路径，testrun 下默认写入本轮报告目录")
		fs.StringVar(&workDir, "work-dir", "", "显式保留独立消费目录，省略时结束后自动清理")
		fs.StringVar(&npmRegistry, "npm-registry", "https://registry.npmjs.org/", "npm 注册表地址")
		fs.StringVar(&ghcrDigest, "ghcr-digest", "", "GHCR 多架构索引的完整 sha256 摘要")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("存在未识别的位置参数")
	}
	var m manifest
	var err error
	switch args[0] {
	case "plan":
		p, err := plan(ctx, ".", mode, *version, *revision)
		if err != nil {
			return err
		}
		return p.report(mode)
	case "deliver":
		return deliver(ctx, *dir, mode, releasePlan{Version: *version, Revision: *revision, Existing: existing})
	case "build":
		m, err = build(ctx, *dir, *version, *revision)
	case "verify":
		m, err = verify(*dir, target, *version, *revision)
	case "smoke":
		return smoke(ctx, *dir, target, *version, *revision)
	case "consume":
		// 只交付核验摘要，安装目录和每轮隔离的模块缓存仍按默认行为回收。
		if dir := os.Getenv("MC_TEST_REPORTS"); dir != "" && report == "" {
			report = filepath.Join(dir, "consumer.json")
		}
		return consume(ctx, consumerOptions{
			Version: *version, Revision: *revision, Channels: channels, Repository: repository,
			Previous: previous, Report: report, WorkDir: workDir, NPMRegistry: npmRegistry,
			GHCRDigest: ghcrDigest,
		})
	default:
		return fmt.Errorf("未知命令 %q", args[0])
	}
	if err != nil {
		return err
	}
	if target == "" {
		target = "全部平台"
	}
	fmt.Printf("核验通过 %s %s %s mcproto %s\n", target, m.Version, m.Revision, m.MCProtoVersion)
	return nil
}
