package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegistryRecovery(t *testing.T) {
	s, g := fixtureGitHub(t, "")
	version := packageVersion(g.plan.Version)
	if version != "1.2.3" {
		t.Fatal("包版本必须去掉 v 前缀")
	}
	pkg := releaseFile{"mcbot.tgz", 3, hashBytes([]byte("pkg"))}
	writes := []string{}
	failed := true
	registry := func(name string, state *inventory) channel {
		return channel{
			name: name, version: version, files: []releaseFile{pkg},
			read: func(context.Context) (inventory, error) { return *state, nil },
			write: func(_ context.Context, pending []releaseFile) error {
				if name == "npm" && failed {
					return errors.New("模拟注册表中断")
				}
				if !slices.Equal(pending, []releaseFile{pkg}) || state.Published {
					t.Fatal("尝试覆盖注册表已有包")
				}
				*state = inventory{g.head, pending, true}
				writes = append(writes, name)
				return nil
			},
		}
	}
	var packages, npm inventory
	run := func() error {
		return reconcile(t.Context(), g.head, false, g.channel(), registry("GitHub Packages", &packages), registry("npm", &npm))
	}
	// 后续渠道在预检遇到冲突时，连第一个标签也不能创建。
	for _, conflict := range []inventory{
		{g.head, []releaseFile{{pkg.Name, pkg.Size, hashBytes([]byte("bad"))}}, true},
		{strings.Repeat("b", 40), []releaseFile{pkg}, true},
		{"", []releaseFile{pkg}, true},
	} {
		npm = conflict
		if err := run(); err == nil {
			t.Fatal("冲突被放行")
		}
		s.expect()
		if len(writes) != 0 {
			t.Fatal("预检发生写入")
		}
	}
	npm = inventory{}
	if err := run(); err == nil || !strings.Contains(err.Error(), "npm") {
		t.Fatalf("未定位失败渠道 %v", err)
	}
	if len(s.writes) != 10 || !slices.Equal(writes, []string{"GitHub Packages"}) {
		t.Fatal("中断前渠道状态错误")
	}
	s.writes = nil
	failed = false
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	s.expect()
	if !slices.Equal(writes, []string{"GitHub Packages", "npm"}) {
		t.Fatalf("渠道写入 %v", writes)
	}
}

// 即使两个调用同时读到空注册表，也只能创建一次。冲突方重试后应只读退出。
func TestConcurrentRequests(t *testing.T) {
	revision := strings.Repeat("a", 40)
	file := releaseFile{"example.tgz", 3, hashBytes([]byte("pkg"))}
	var mu sync.Mutex
	var state inventory
	var writes []releaseFile
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	conflict := errors.New("同版已存在")
	registry := channel{
		name: "测试注册表", version: "1.2.3", files: []releaseFile{file},
		read: func(context.Context) (inventory, error) {
			mu.Lock()
			defer mu.Unlock()
			return state, nil
		},
		write: func(ctx context.Context, pending []releaseFile) error {
			ready <- struct{}{}
			select {
			case <-start:
			case <-ctx.Done():
				return ctx.Err()
			}
			mu.Lock()
			defer mu.Unlock()
			if state.Published {
				return conflict
			}
			writes = append(writes, pending...)
			state = inventory{revision, pending, true}
			return nil
		},
	}
	results := make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		go func() { results <- reconcile(ctx, revision, false, registry) }()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-results:
			t.Fatalf("尚未同时进入写入阶段就返回 %v", err)
		case <-ctx.Done():
			t.Fatal("等待两个并发请求超时")
		}
	}
	close(start)
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, conflict) || b == nil && errors.Is(a, conflict)) {
		t.Fatalf("未按预期得到一次成功、一次冲突 %v %v", a, b)
	}
	if err := reconcile(t.Context(), revision, false, registry); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(writes, []releaseFile{file}) {
		t.Fatalf("实际写入 %v", writes)
	}
}
