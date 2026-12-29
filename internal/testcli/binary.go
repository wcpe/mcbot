// Package testcli 为同一测试进程提供一份按需构建的 CLI。每个用例仍启动独立子进程。
package testcli

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"testing"
)

var (
	path  string
	build = sync.OnceValue(func() error {
		pattern := "mcbot-test-*"
		if runtime.GOOS == "windows" {
			pattern += ".exe"
		}
		file, err := os.CreateTemp("", pattern)
		if err != nil {
			return err
		}
		path = file.Name()
		if err := file.Close(); err != nil {
			return err
		}
		cmd := exec.Command("go", "build", "-mod=readonly", "-o", path, "github.com/wcpe/mcbot/cmd/mcbot")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("构建 CLI 失败: %w %s", err, out)
		}
		return nil
	})
)

// Path 在首次需要子进程时构建，避免只跑单元测试或列出名称也触发链接。
func Path(t *testing.T) string {
	t.Helper()
	if err := build(); err != nil {
		t.Fatal(err)
	}
	return path
}

// Main 将程序生命周期限制在当前包的这次测试中，不跨轮次复用旧程序。
func Main(m *testing.M) {
	code := m.Run()
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "回收测试程序失败，请检查进程是否已退出")
			code = 1
		}
	}
	os.Exit(code)
}
