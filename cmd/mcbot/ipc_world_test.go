package main

// IPC spawn 世界模型装配回归：World 缺失会让重力物理整条不启动——
// bot 悬空不落、水平碰撞裁决退化，跨维度传送后悬浮失真。
// 锁定装配契约：spawn 工厂构造的 bot 必须带 WorldStore。

import (
	"testing"

	"github.com/wcpe/mcproto/version"
)

func TestIpcSpawnFactoryInstallsWorldStore(t *testing.T) {
	b := newIPCBot(ipcCommand{Username: "w1", Protocol: 763}, version.NewRegistry())
	if b.World == nil {
		t.Fatal("spawn 装配必须带 WorldStore——缺失则重力/碰撞失效")
	}
}

func TestIpcSpawnFactoryCarriesIdentity(t *testing.T) {
	b := newIPCBot(ipcCommand{Username: "w2", Protocol: 767}, version.NewRegistry())
	if b.Username != "w2" || b.Protocol != 767 {
		t.Fatalf("身份字段错位: %s/%d", b.Username, b.Protocol)
	}
}
