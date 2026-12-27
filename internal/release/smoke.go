package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 冒烟仅运行本次 CI 产物。校验任意下载文件应使用不启动子进程的 verify。
func smoke(ctx context.Context, dir, target, version, revision string) error {
	host := runtime.GOOS + "/" + runtime.GOARCH
	if target != "" && target != host {
		return fmt.Errorf("当前平台 %s 无法作为 %s 的原生执行环境", host, target)
	}
	m, err := verify(dir, host, version, revision)
	if err != nil {
		return err
	}
	for _, a := range m.Assets {
		if a.key() != host {
			continue
		}
		path, err := filepath.Abs(filepath.Join(dir, a.File))
		if err != nil {
			return err
		}
		// Actions 的归档格式不保留执行位。只对已验证的本机副本恢复执行权限。
		if runtime.GOOS != "windows" {
			if err = os.Chmod(path, 0755); err != nil {
				return err
			}
		}
		if err = probeCLI(ctx, path, m); err != nil {
			return err
		}
		fmt.Printf("原生运行通过 %s %s %s，IPC ready / pong / 正常退出\n", host, m.Version, m.Revision)
		return nil
	}
	return fmt.Errorf("不支持当前平台 %s", host)
}

func probeCLI(ctx context.Context, path string, m manifest) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	call := func(input string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.WaitDelay = 2 * time.Second
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("执行 %s 失败: %w", args[0], err)
		}
		if stderr.Len() > 0 {
			return nil, fmt.Errorf("%s 出现额外错误输出", args[0])
		}
		return out, nil
	}
	out, err := call("", "version", "--json")
	if err != nil {
		return err
	}
	var v struct {
		Build, Version, ModuleVersion, Revision, MCProtoVersion, GOOS, GOARCH string
		Modified, MCProtoReplaced                                             *bool
	}
	if err = json.Unmarshal(out, &v); err != nil {
		return err
	}
	if v.Build != "release" || v.Version != m.Version || v.ModuleVersion != m.Version ||
		v.Revision != m.Revision || v.MCProtoVersion != m.MCProtoVersion || v.GOOS != runtime.GOOS || v.GOARCH != runtime.GOARCH ||
		v.Modified == nil || *v.Modified || v.MCProtoReplaced == nil || *v.MCProtoReplaced {
		return fmt.Errorf("原生程序的版本报告与清单不一致")
	}
	out, err = call("{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n", "-ipc")
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for _, want := range []string{"ready", "pong", "exiting"} {
		var msg struct{ Event string }
		if err = dec.Decode(&msg); err != nil || msg.Event != want {
			return fmt.Errorf("IPC 缺少预期事件 %s", want)
		}
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return fmt.Errorf("IPC 退出时存在额外输出")
	}
	return nil
}
