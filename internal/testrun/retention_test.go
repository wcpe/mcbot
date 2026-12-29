package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tempRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func finishedRun(t *testing.T, root, id string, at time.Time, status int) string {
	t.Helper()
	dir := filepath.Join(root, id)
	raw, err := json.Marshal(summary{Owner: owner, ID: id, Finished: at, ExitCode: status})
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "summary.json"), raw)
	return dir
}

func checkExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if want && err != nil || !want && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s 期望存在=%v，实际 %v", filepath.Base(path), want, err)
	}
}

func TestRotate(t *testing.T) {
	root := tempRoot(t)
	now := time.Now()
	p := policy{passed: 1, failed: 2, age: 7 * 24 * time.Hour, bytes: 1 << 20}
	for i, id := range []string{"run-1", "run-2", "run-3", "run-4", "run-5"} {
		status := 0
		if i >= 2 {
			status = 1
		}
		finishedRun(t, root, id, now.Add(-time.Duration(i)*time.Hour), status)
	}
	pin := finishedRun(t, root, "run-6", now.Add(-2*p.age), 1)
	put(t, filepath.Join(pin, ".keep"), nil)
	put(t, filepath.Join(root, "run-7", "reports", "active"), nil)
	put(t, filepath.Join(root, "run-8", "summary.json"), []byte("{"))
	put(t, filepath.Join(root, "run-9", "summary.json"), []byte(`{"owner":"unknown","id":"run-9","finished":"2020-01-01T00:00:00Z"}`))
	for _, id := range []string{"run-10", "run-11"} {
		record := map[string]any{"owner": owner, "id": id, "finished": now.Add(-2 * p.age)}
		if id == "run-11" {
			record["exitCode"] = nil
		}
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(root, id, "summary.json"), raw)
	}
	finishedRun(t, root, "other", now.Add(-2*p.age), 0)
	if err := rotate(root, p, now, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-2", "run-5"} {
		checkExists(t, filepath.Join(root, id), true)
	}
	if err := rotate(root, p, now, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-1", "run-3", "run-4", "run-6", "run-7", "run-8", "run-9", "other"} {
		checkExists(t, filepath.Join(root, id), true)
	}
	for _, id := range []string{"run-2", "run-5"} {
		checkExists(t, filepath.Join(root, id), false)
	}
	if err := rotate(root, p, now.Add(p.age), true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-1", "run-3", "run-4"} {
		checkExists(t, filepath.Join(root, id), false)
	}
	checkExists(t, pin, true)
	checkExists(t, filepath.Join(root, "run-10"), true)
	checkExists(t, filepath.Join(root, "run-11"), true)
}

func TestInvalidFlagsRedacted(t *testing.T) {
	const marker = "synthetic-private-marker"
	for _, args := range [][]string{{"clean", "-max-age", marker}, {"--" + marker}, {"-jobs", marker}} {
		code, err := run(context.Background(), args)
		if code != 2 || err == nil || strings.Contains(err.Error(), marker) {
			t.Fatal("错误参数未拒绝或被回显")
		}
	}
}

func TestSizeAndBoundary(t *testing.T) {
	root := tempRoot(t)
	now := time.Now()
	p := policy{passed: 3, failed: 3, age: time.Hour, bytes: 1024}
	newest := finishedRun(t, root, "run-1", now, 0)
	older := finishedRun(t, root, "run-2", now.Add(-time.Minute), 1)
	huge := finishedRun(t, root, "run-3", now.Add(time.Second), 1)
	for _, dir := range []string{newest, older} {
		put(t, filepath.Join(dir, "reports", "sample"), make([]byte, 600))
	}
	put(t, filepath.Join(huge, "reports", "large"), make([]byte, 2048))
	outside := tempRoot(t)
	info, err := os.Lstat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if removeOwned(root, outside, info) == nil || removeOwned(root, newest, info) == nil {
		t.Fatal("未拒绝越界或已替换的目录")
	}
	checkExists(t, outside, true)
	if err := rotate(root, p, now, true); err != nil {
		t.Fatal(err)
	}
	checkExists(t, newest, true)
	checkExists(t, older, false)
	checkExists(t, huge, false)
}

func TestLinkBoundary(t *testing.T) {
	repo, outside := tempRoot(t), tempRoot(t)
	target := finishedRun(t, outside, "run-4", time.Now(), 0)
	sentinel := filepath.Join(target, "sentinel")
	put(t, sentinel, []byte("protected"))
	if err := os.Symlink(outside, filepath.Join(repo, ".tmp")); err != nil {
		t.Log("当前系统不允许创建符号链接，其他路径边界仍单独验证")
		return
	}
	if _, err := managedRoot(repo, true); err == nil {
		t.Fatal("允许了链接根目录")
	}
	root := tempRoot(t)
	if err := os.Symlink(target, filepath.Join(root, "run-4")); err != nil {
		t.Fatal(err)
	}
	dir := finishedRun(t, root, "run-5", time.Now(), 0)
	if err := os.Symlink(target, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := rotate(root, policy{}, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	checkExists(t, dir, false)
	checkExists(t, filepath.Join(root, "run-4"), true)
	checkExists(t, sentinel, true)
}

func TestRunHelper(t *testing.T) {
	if os.Getenv("TEST_ARTIFACT_FIXTURE") != "child" {
		return
	}
	work := os.Getenv("MC_TEST_WORK")
	if work == "" || work != os.TempDir() || os.Getenv("GOWORK") != "off" || os.Getenv("GOMAXPROCS") != "1" {
		t.Fatal("临时目录未隔离")
	}
	put(t, filepath.Join(work, "modcache", "discard"), make([]byte, 1024))
	put(t, filepath.Join(os.Getenv("MC_TEST_REPORTS"), "result"), []byte(work))
	if os.Getenv("TEST_ARTIFACT_FAIL") == "yes" {
		os.Exit(7)
	}
}

func TestRealCommand(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_ARTIFACT_FIXTURE", "child")
	t.Setenv("TEST_ARTIFACT_FAIL", "no")
	for _, status := range []int{0, 7} {
		root := tempRoot(t)
		if status != 0 {
			t.Setenv("TEST_ARTIFACT_FAIL", "yes")
		}
		p := policy{passed: 1, failed: 1, age: time.Hour, bytes: 1 << 20}
		code, err := execute(context.Background(), root, p, []string{exe, "-test.run=^TestRunHelper$", "--", "sample-private-arg"}, 1)
		if code != status || err != nil {
			t.Fatalf("退出状态 %d %v", code, err)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 1 {
			t.Fatal("未保留唯一记录")
		}
		dir := filepath.Join(root, entries[0].Name())
		work, err := os.ReadFile(filepath.Join(dir, "reports", "result"))
		if err != nil || len(work) == 0 {
			t.Fatal("未保留报告")
		}
		checkExists(t, string(work), false)
		raw, err := os.ReadFile(filepath.Join(dir, "summary.json"))
		var s summary
		if err != nil || json.Unmarshal(raw, &s) != nil || s.ExitCode != status || strings.Contains(string(raw), "sample-private-arg") || strings.Contains(string(raw), string(work)) {
			t.Fatal("测试状态或摘要白名单错误")
		}
	}
}

func TestConcurrentRuns(t *testing.T) {
	root := tempRoot(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_ARTIFACT_FIXTURE", "child")
	t.Setenv("TEST_ARTIFACT_FAIL", "no")
	p := policy{passed: 1, failed: 1, age: time.Hour, bytes: 1 << 20}
	active := filepath.Join(root, "run-10", "reports", "sentinel")
	put(t, active, []byte("writing"))
	done := make(chan error, 3)
	for i := 0; i < cap(done); i++ {
		go func() {
			code, err := execute(context.Background(), root, p, []string{exe, "-test.run=^TestRunHelper$"}, 1)
			if code != 0 && err == nil {
				err = errors.New("子进程退出失败")
			}
			done <- err
		}()
	}
	for i := 0; i < cap(done); i++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	checkExists(t, active, true)
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("并发收尾后目录数 %d，预期 1 个活动目录和 1 份记录", len(entries))
	}
}

func TestCancellation(t *testing.T) {
	root := tempRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	work := tempRoot(t)
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, work)
	}
	code, err := invoke(ctx, root, []string{exe, "-test.run=^TestRunHelper$"}, 1)
	if err == nil || code == 0 {
		t.Fatal("已取消的测试不能报告成功")
	}
	items, err := os.ReadDir(work)
	if err != nil || len(items) > 0 {
		t.Fatalf("中断后残留 %d 项", len(items))
	}
}
