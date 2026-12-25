package main

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcproto/modproto"
)

func TestProfileCLIExitCodes(t *testing.T) {
	for _, args := range [][]string{{"-modsim", "quilt"}, {"-protocol", "1.21.99"}, {"-modsim", "forge", "-mods", "Bad-Mod"}} {
		if code := runCLI(append(args, "-addr", "127.0.0.1:0", "-jitter=false")); code != 2 {
			t.Fatalf("非法配置 %v 返回 %d，期望 2", args, code)
		}
	}
	// 对端观察真正发出的握手协议号，随后拒绝登录，防止脚本把连接失败当作成功。
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	exit := make(chan int, 1)
	go func() {
		exit <- runCLI([]string{"-protocol", "1.21.1", "-modsim", "NeoForge", "-addr", ln.Addr().String(), "-jitter=false"})
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	for i := 0; i < 2; i++ {
		n, err := binary.ReadUvarint(r)
		if err != nil || n < 3 || n > 512 {
			t.Fatalf("登录帧长度错误：%d, %v", n, err)
		}
		frame := make([]byte, n)
		if _, err := io.ReadFull(r, frame); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if protocol, _ := binary.Uvarint(frame[1:]); frame[0] != 0 || protocol != 767 {
				t.Fatalf("1.21.1 实际握手协议错误：%x", frame)
			}
		}
	}
	if _, err := conn.Write([]byte("\x08\x00\x06\"deny\"")); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-exit:
		if code != 1 {
			t.Fatalf("服务端拒绝登录应返回 1，实际 %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("服务端拒绝登录后 CLI 未退出")
	}
}

func TestParseModProfile(t *testing.T) {
	if p, err := parseModProfile("", "", ""); err != nil || p != nil {
		t.Fatalf("默认应为普通客户端: %+v, %v", p, err)
	}
	for _, name := range []string{"fabric", "forge", "neoforge"} {
		p, err := parseModProfile("  "+strings.ToUpper(name)+" ", " demo, ", " test:sync, , test:sync, test:data ")
		if err != nil {
			t.Fatal(err)
		}
		if p == nil || string(p.Loader) != name || p.Brand() != name || len(p.Mods) != 1 || p.Mods[0].ID != "demo" {
			t.Fatalf("%s 画像不符: %+v", name, p)
		}
		if !slices.Equal(p.Channels, []string{"test:sync", "test:data"}) {
			t.Fatalf("通道排序或去重错误: %v", p.Channels)
		}
		seq := modproto.PlayAnnounce(*p)
		if len(seq) != 2 || seq[1][0] != "minecraft:brand" || modproto.DecodeBrand([]byte(seq[1][1])) != name {
			t.Fatalf("%s 画像没有实际用于品牌宣告: %v", name, seq)
		}
	}
}

func TestParseModProfileRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []struct{ loader, mods, channels, want string }{
		{"quilt", "", "", "不支持"},
		{"forge", "Bad-Mod", "", "mod id"},
		{"", "demo", "", "-modsim"},
		{"", "", "test:sync", "-modsim"},
		{"fabric", "", "test:sync\x00other:channel", "通道"},
	} {
		if _, err := parseModProfile(tc.loader, tc.mods, tc.channels); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v 应在创建机器人前拒绝，得到 %v", tc, err)
		}
	}
}
