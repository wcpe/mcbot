//go:build unix

package main

import (
	"io"
	"syscall"
	"testing"
)

// 容器依赖 143 区分受控 SIGTERM 和强杀。保持 stdin 打开，排除 EOF 假阳性。
func TestProcessSignals(t *testing.T) {
	bin := buildIPCTestBinary(t)
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		exit int
		cli  bool
	}{
		{"sigterm", syscall.SIGTERM, 143, false},
		{"sigint", syscall.SIGINT, 130, false},
		{"cli-term", syscall.SIGTERM, 143, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, peer := blockedLogin(t, bin, tc.cli)
			if err := p.cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			p.wait(tc.exit, "")
			if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("服务端未看到连接关闭 %v", err)
			}
			if !tc.cli {
				events := p.events()
				if eventNames(events) != "ready,negotiated,connect_failed,exiting" || events[2].ErrorCode != "CONNECT_CANCELLED" || events[3].Reason != tc.name {
					t.Fatalf("信号退场事件错误 %+v", events)
				}
			}
		})
	}
}
