package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// 只有本模块写出的完成记录才属于轮换范围。旧的 .tmp、发布文件和其他工作树不参与扫描。
const owner = "github.com/wcpe/mcbot/testrun/v1"

var runName = regexp.MustCompile(`^run-[0-9]+$`)

type policy struct {
	passed, failed int
	age            time.Duration
	bytes          int64
}

type summary struct {
	Owner    string    `json:"owner"`
	ID       string    `json:"id"`
	Finished time.Time `json:"finished"`
	ExitCode int       `json:"exitCode"`
}

type entry struct {
	summary
	size int64
	info fs.FileInfo
}

func realDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return fmt.Errorf("拒绝使用链接或非普通目录 %s", filepath.Base(path))
	}
	return nil
}

func managedRoot(repo string, create bool) (string, error) {
	path := repo
	for _, name := range []string{".tmp", "test-runs"} {
		path = filepath.Join(path, name)
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", err
			}
		}
		if err := realDir(path); err != nil {
			return "", err
		}
	}
	return path, nil
}

// 先核对父目录及文件身份，再允许删除。路径只来自本次创建或枚举，绝不拼接报告提供的路径。
func removeOwned(parent, path string, want fs.FileInfo) error {
	if !filepath.IsAbs(path) || filepath.Dir(path) != parent || filepath.Clean(path) != path || want == nil {
		return errors.New("清理路径超出测试目录")
	}
	if err := realDir(parent); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if filepath.Clean(resolved) != path || !current.IsDir() || !os.SameFile(want, current) {
		return errors.New("测试目录已被替换")
	}
	return os.RemoveAll(path)
}

func inspect(root, name string) (*entry, error) {
	if !runName.MatchString(name) {
		return nil, nil
	}
	dir := filepath.Join(root, name)
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, nil
	}
	if _, err := os.Lstat(filepath.Join(dir, ".keep")); !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	marker := filepath.Join(dir, "summary.json")
	file, err := os.Lstat(marker)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !file.Mode().IsRegular() || file.Size() > 4096 {
		return nil, nil
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return nil, err
	}
	// 缺失或为 null 的退出码不能默认为成功，否则残缺记录会被自动删除。
	e := entry{info: info, summary: summary{ExitCode: -1}}
	if json.Unmarshal(raw, &e.summary) != nil || e.Owner != owner || e.ID != name || e.Finished.IsZero() || e.ExitCode < 0 {
		return nil, nil
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// 报告目录可能包含链接，只统计本目录中的普通文件。
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			e.size += info.Size()
		}
		return nil
	})
	return &e, err
}

// 只在扫描和回收时持有跨进程锁。不能按锁的年龄强行接管，慢盘上可能仍在删除。
func rotate(root string, p policy, now time.Time, apply bool) (resultErr error) {
	if err := realDir(root); err != nil {
		return err
	}
	if apply {
		lock := filepath.Join(root, ".rotate")
		until := time.Now().Add(10 * time.Second)
		for {
			err := os.Mkdir(lock, 0700)
			if err == nil {
				break
			}
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			if time.Now().After(until) {
				return errors.New("报告轮换锁被占用，请确认是否仍有测试在收尾")
			}
			time.Sleep(40 * time.Millisecond)
		}
		defer func() { resultErr = errors.Join(resultErr, os.Remove(lock)) }()
	}
	items, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var finished []*entry
	for _, d := range items {
		if !d.IsDir() {
			continue
		}
		e, err := inspect(root, d.Name())
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if e != nil {
			finished = append(finished, e)
		}
	}
	sort.SliceStable(finished, func(i, j int) bool { return finished[i].Finished.After(finished[j].Finished) })
	for _, e := range finished {
		left := &p.passed
		if e.ExitCode != 0 {
			left = &p.failed
		}
		reason := ""
		switch {
		case now.Sub(e.Finished) >= p.age:
			reason = "过期"
		case *left == 0:
			reason = "超过保留份数"
		case e.size > p.bytes:
			reason = "超过容量"
		default:
			*left = *left - 1
			p.bytes -= e.size
			continue
		}
		if !apply {
			fmt.Fprintf(os.Stderr, "将清理 %s（%s，%d 字节）\n", e.ID, reason, e.size)
			continue
		}
		// 并发结束的另一轮可能已清理该目录，或维护者刚刚标记了保留。
		dir := filepath.Join(root, e.ID)
		if _, err := os.Lstat(filepath.Join(dir, ".keep")); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			continue
		}
		if err := removeOwned(root, dir, e.info); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return err
		}
		fmt.Fprintf(os.Stderr, "已清理 %s（%s，%d 字节）\n", e.ID, reason, e.size)
	}
	return nil
}
