// 命令 testrun 在独立临时目录中保存测试中间产物，只轮换显式交付的报告。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code, err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		// 文件系统错误可能带有本地账户、缓存目录或文件名。
		var pathErr *fs.PathError
		var linkErr *os.LinkError
		if errors.As(err, &pathErr) || errors.As(err, &linkErr) {
			fmt.Fprintln(os.Stderr, "测试目录操作失败，请检查权限、路径和文件占用")
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(ctx context.Context, args []string) (int, error) {
	clean := len(args) > 0 && args[0] == "clean"
	if clean {
		args = args[1:]
	}
	flags := flag.NewFlagSet("testrun", flag.ContinueOnError)
	// flag 默认会把无效选项和值复制到错误文本。帮助只在显式请求时显示。
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法：go run -p=2 ./internal/testrun [clean -apply] [保留参数] [-- 命令 参数...]")
		flags.PrintDefaults()
	}
	var p policy
	jobs := flags.Int("jobs", min(2, runtime.GOMAXPROCS(0)), "每个 Go 子进程的默认并行度")
	flags.IntVar(&p.passed, "keep-pass", 1, "保留最近成功次数")
	flags.IntVar(&p.failed, "keep-fail", 2, "保留最近失败次数")
	flags.DurationVar(&p.age, "max-age", 7*24*time.Hour, "报告最长保留时间")
	mib := flags.Int64("max-mib", 32, "报告总量上限（MiB）")
	apply := flags.Bool("apply", false, "手动清理时实际删除，默认仅预览")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(os.Stderr)
			flags.Usage()
			return 0, nil
		}
		return 2, errors.New("测试入口参数无效，请用 --help 查看用法")
	}
	if *jobs < 1 || *jobs > runtime.NumCPU() || p.passed < 0 || p.failed < 0 || p.age <= 0 || *mib < 1 || *mib > 1<<42 || (!clean && *apply) || (clean && flags.NArg() != 0) {
		return 2, errors.New("轮换参数或清理命令无效")
	}
	p.bytes = *mib << 20
	dir, err := os.Getwd()
	if err != nil {
		return 1, err
	}
	repo, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return 1, err
	}
	mod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil || strings.TrimSpace(strings.SplitN(string(mod), "\n", 2)[0]) != "module github.com/wcpe/mcbot" {
		return 2, errors.New("请在 mcbot 仓库根目录执行")
	}
	root, err := managedRoot(repo, !clean)
	if clean && errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 1, err
	}
	if clean {
		return 0, rotate(root, p, time.Now(), *apply)
	}
	cmd := flags.Args()
	if len(cmd) == 0 {
		// TestStandalone 内部已包含独立安装、对外 SDK、全量测试和 vet。
		cmd = []string{"go", "test", "-count=1", "-tags=standalone", "-timeout=12m", "-v", "./internal/standalone"}
	}
	return execute(ctx, root, p, cmd, *jobs)
}

func execute(ctx context.Context, root string, p policy, args []string, jobs int) (int, error) {
	if err := rotate(root, p, time.Now(), true); err != nil {
		return 1, err
	}
	dir, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return 1, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return 1, err
	}
	reports := filepath.Join(dir, "reports")
	if err := os.Mkdir(reports, 0700); err != nil {
		return 1, err
	}
	code, testErr := invoke(ctx, reports, args, jobs)
	if testErr != nil && code == 0 {
		code = 1
	}
	// 结束标记最后写入。运行中、意外中断或缺少完整标记的目录不会被其他进程回收。
	if err := realDir(root); err != nil {
		return code, errors.Join(testErr, err)
	}
	current, err := os.Lstat(dir)
	if err != nil || !current.IsDir() || !os.SameFile(info, current) {
		return code, errors.Join(testErr, errors.New("报告目录已变化"))
	}
	record := summary{Owner: owner, ID: filepath.Base(dir), Finished: time.Now().UTC(), ExitCode: code}
	// 轮换可能在其他进程同时开始，先关闭文件再发布可见标记。
	staging := filepath.Join(dir, ".writing")
	f, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return code, errors.Join(testErr, err)
	}
	err = json.NewEncoder(f).Encode(record)
	if err = errors.Join(err, f.Close()); err != nil {
		return code, errors.Join(testErr, err)
	}
	if err := os.Rename(staging, filepath.Join(dir, "summary.json")); err != nil {
		return code, errors.Join(testErr, err)
	}
	fmt.Fprintf(os.Stderr, "测试记录 .tmp/test-runs/%s，退出码 %d\n", record.ID, code)
	return code, errors.Join(testErr, rotate(root, p, time.Now(), true))
}

// 工作目录仍是仓库根。将子进程的普通临时文件和专用重型产物集中至本轮独占空间。
// 不改变开发机的 Go 和 npm 共享缓存，不在历史记录中保存命令行、环境变量或原始输出。
func invoke(ctx context.Context, reports string, args []string, jobs int) (code int, err error) {
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		return 1, err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return 1, err
	}
	work, err := os.MkdirTemp(base, "mc-test-")
	if err != nil {
		return 1, err
	}
	info, err := os.Lstat(work)
	if err != nil {
		return 1, err
	}
	defer func() { err = errors.Join(err, removeOwned(base, work, info)) }()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// 嵌套的 go build、go test 和 go install 也会继承这个预算，不修改用户全局设置。
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOMAXPROCS="+strconv.Itoa(jobs), "TMPDIR="+work, "TMP="+work, "TEMP="+work,
		"MC_TEST_WORK="+work, "MC_TEST_REPORTS="+reports)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 130, errors.New("测试中断")
		}
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 {
			return cmd.ProcessState.ExitCode(), nil
		}
		return 1, errors.New("无法启动或完成测试命令")
	}
	return 0, nil
}
