package main

import (
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/testkit"
)

func TestSpawnProfileValidation(t *testing.T) {
	for _, c := range []ipcCommand{
		{Loader: "unknown"}, {Loader: "fabric", Protocol: 47}, {Loader: "vanilla", Mods: []string{"mod"}},
		{Loader: "forge", Protocol: 763, Mods: []string{"bad,id"}},
		{Loader: "fabric", Protocol: 767, ModChannels: []string{"bad"}},
		{Loader: "fabric", Protocol: 767, ModChannels: []string{"minecraft:register"}},
	} {
		if _, err := spawnProfile(c); err == nil {
			t.Fatalf("允许非法画像 %v", c.Loader)
		}
	}
	if p, err := spawnProfile(ipcCommand{}); err != nil || p != nil {
		t.Fatal("原版行为变化")
	}
	s := newIPCSession()
	if err := s.validate(ipcCommand{Cmd: "spawn", Loader: "fabric"}); err == nil {
		t.Fatal("未协商画像创建")
	}
	for _, p := range []int32{4, 47, 763, 767, 779} {
		caps := s.capabilities(ipcCommand{GameProtocol: p}, nil).Capabilities
		if (len(caps.IPCSpawnProfiles) == 1) != (p < 393) || caps.ServerJavaMajor == 0 {
			t.Errorf("协议 %d 画像或运行时不符", p)
		}
	}
}

func TestIPCProfileIsolatedHandshake(t *testing.T) {
	for _, forge := range []bool{false, true} {
		s := newIPCSession()
		server := &testkit.MockServer{Addr: "127.0.0.1:0", Forge: forge}
		saw := make(chan bool, 1)
		server.OnForgeValidation = func(_ net.Conn, ok bool, _ string) { saw <- ok }
		if err := server.Listen(); err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		c := ipcCommand{Cmd: "spawn", Protocol: 763, Loader: "forge", Username: "Example", Mods: []string{"examplemod"}, ModChannels: []string{"demo:probe"}}
		p, err := spawnProfile(c)
		if err != nil || p.Loader != modproto.LoaderForge {
			t.Fatal("画像解析失败")
		}
		b := newIPCBot(c, s.registry)
		b.ModProfile(*p)
		if err := b.Connect(server.BoundAddr().String()); err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		go b.Run()
		ev := s.capabilities(ipcCommand{ID: "bot"}, &ipcBot{b: b})
		got := ev.Capabilities.ServerHandshake
		if forge {
			select {
			case ok := <-saw:
				if !ok {
					t.Fatal("对端拒绝握手")
				}
			case <-time.After(time.Second):
				t.Fatal("握手超时")
			}
			if got != "forge" {
				t.Fatal("握手未观测")
			}
		} else if got != "none" {
			t.Fatal("普通服务端不应计为专用握手")
		}
		b.Close()
		<-b.Done()
	}
}
