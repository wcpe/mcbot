package main

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestReconnectDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan bool, 1)
		go func() { result <- waitReconnect(ctx, 30*time.Second) }()
		synctest.Wait()
		time.Sleep(30*time.Second - time.Nanosecond)
		synctest.Wait()
		if len(result) != 0 {
			t.Fatal("离场窗口不足")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if len(result) != 1 || !<-result {
			t.Fatal("到期后没有触发重连")
		}
		cancel()
		if waitReconnect(ctx, 0) {
			t.Fatal("取消与到期同时发生时错误重连")
		}
	})
}

func TestIPCBackendRestart(t *testing.T) {
	c, ln := lifecycleClient(t)
	address := ln.Addr().(*net.TCPAddr)
	messageConnect(t, c, ln, "a", 763, 1)
	ln.Close()
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", Generation: 1, RequestID: "restart", Reconnect: &ipcclient.ReconnectPolicy{MaxAttempts: 2, DelayMS: 250}})
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	retryEvent(t, c, "waiting", "restart", 1, 1)
	retryEvent(t, c, "connecting", "restart", 2, 1)
	if !lifecycleNext(t, c, "connect_failed", "a", 2, 1, 0).Retryable {
		t.Fatal("停服拨号未识别")
	}
	retryEvent(t, c, "waiting", "restart", 2, 2)
	restarted, err := net.ListenTCP("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	retryEvent(t, c, "connecting", "restart", 3, 2)
	conn, r := acceptConfigClient(t, restarted, "Probea")
	loginConfigClient(t, conn)
	lifecycleNext(t, c, "login", "a", 3, 1, 0)
	lifecycleNext(t, c, "connected", "a", 3, 2, 0)
	lifecyclePosition(t, &batchPeer{Conn: conn, r: r}, 4)
	lifecycleNext(t, c, "spawned", "a", 3, 3, 1)
	retryEvent(t, c, "completed", "restart", 3, 2)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 3, 4, 0)
	lifecycleQuit(t, c)
}

func TestIPCAutoReconnect(t *testing.T) {
	for _, kind := range []string{"reject", "exhaust", "cancel_dial", "quit", "resume"} {
		t.Run(kind, func(t *testing.T) {
			c, ln := lifecycleClient(t)
			messageSend(t, c, ipcCommand{Cmd: "spawn", ID: "a", Username: "Probea", GameProtocol: 763, Addr: ln.Addr().String(), RequestID: "join", LifecycleEvents: true, Reconnect: &ipcclient.ReconnectPolicy{DelayMS: 30, MaxAttempts: 2}})
			conn, r := acceptConfigClient(t, ln, "Probea")
			if kind == "reject" {
				lifecycleWrite(t, &batchPeer{Conn: conn}, []byte{0, 2, '{', '}'})
				if lifecycleNext(t, c, "connect_failed", "a", 1, 1, 0).Reason != "login_rejected" {
					t.Fatal("未识别拒绝登录")
				}
				retryEvent(t, c, "failed", "join", 1, 0)
				lifecycleQuit(t, c)
				return
			}
			loginConfigClient(t, conn)
			lifecycleNext(t, c, "login", "a", 1, 1, 0)
			lifecycleNext(t, c, "connected", "a", 1, 2, 0)
			lifecyclePosition(t, &batchPeer{Conn: conn, r: r}, 3)
			lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
			if kind == "exhaust" {
				ln.Close()
			}
			conn.Close()
			if lifecycleNext(t, c, "disconnected", "a", 1, 4, 0).Reason != "network_lost" {
				t.Fatal("未区分意外断线")
			}
			retryEvent(t, c, "waiting", "join", 1, 1)
			retryEvent(t, c, "connecting", "join", 2, 1)
			if kind == "exhaust" {
				lifecycleNext(t, c, "connect_failed", "a", 2, 1, 0)
				retryEvent(t, c, "waiting", "join", 2, 2)
				retryEvent(t, c, "connecting", "join", 3, 2)
				lifecycleNext(t, c, "connect_failed", "a", 3, 1, 0)
				if retryEvent(t, c, "failed", "join", 3, 2).ErrorCode != "RECONNECT_EXHAUSTED" {
					t.Fatal("缺少重试耗尽终态")
				}
			} else {
				next, reader := acceptConfigClient(t, ln, "Probea")
				if kind == "resume" {
					loginConfigClient(t, next)
					lifecycleNext(t, c, "login", "a", 2, 1, 0)
					lifecycleNext(t, c, "connected", "a", 2, 2, 0)
					lifecyclePosition(t, &batchPeer{Conn: next, r: reader}, 4)
					lifecycleNext(t, c, "spawned", "a", 2, 3, 1)
					retryEvent(t, c, "completed", "join", 2, 1)
					next.Close()
					lifecycleNext(t, c, "disconnected", "a", 2, 4, 0)
				} else {
					if kind == "quit" {
						messageSend(t, c, ipcCommand{Cmd: "quit"})
					} else {
						messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", Generation: 2})
					}
					if lifecycleNext(t, c, "connect_failed", "a", 2, 1, 0).ErrorCode != "CONNECT_CANCELLED" {
						t.Fatal("未取消登录")
					}
					retryEvent(t, c, "cancelled", "join", 2, 1)
					if configFrame(t, reader) != nil {
						t.Fatal("取消后仍有出站帧")
					}
				}
			}
			lifecycleQuit(t, c)
		})
	}
}

func retryEvent(t *testing.T, c *ipcclient.Client, status, req string, gen uint64, attempt int) ipcEvent {
	t.Helper()
	ev := messageNext(t, c, "reconnect", "a")
	if ev.Status != status || ev.RequestID != req || ev.Generation != gen || ev.Attempt != attempt || ev.Terminal != (status != "waiting" && status != "connecting") {
		t.Fatalf("重连阶段、请求归属或终态不符 %+v", ev)
	}
	return ev
}

func TestIPCPlannedLeave(t *testing.T) {
	c, ln := lifecycleClient(t)
	p := messageConnect(t, c, ln, "a", 763, 1)
	lifecyclePosition(t, p, 1)
	lifecycleNext(t, c, "spawned", "a", 1, 3, 1)
	req := waitRequest("before")
	startMessageWait(t, c, req)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", RequestID: "leave", Generation: 1, Reconnect: &ipcclient.ReconnectPolicy{DelayMS: 100, MaxAttempts: 1}})
	expectMessageAction(t, c, req, "cancelled", "ACTION_CONNECTION_ENDED")
	lifecycleNext(t, c, "disconnected", "a", 1, 4, 0)
	retryEvent(t, c, "waiting", "leave", 1, 1)
	retryEvent(t, c, "connecting", "leave", 2, 1)
	conn, r := acceptConfigClient(t, ln, "Probea")
	loginConfigClient(t, conn)
	lifecycleNext(t, c, "login", "a", 2, 1, 0)
	lifecycleNext(t, c, "connected", "a", 2, 2, 0)
	early := ipcCommand{Cmd: "switch_item", ID: "a", RequestID: "early", Slot: 3}
	messageSend(t, c, early)
	early.Generation = 2
	expectMessageAction(t, c, early, "accepted", "")
	expectMessageAction(t, c, early, "failed", "ACTION_NOT_READY")
	messageSend(t, c, ipcCommand{Cmd: "ping"})
	messageNext(t, c, "pong", "")
	lifecyclePosition(t, &batchPeer{Conn: conn, r: r}, 2)
	lifecycleNext(t, c, "spawned", "a", 2, 3, 1)
	retryEvent(t, c, "completed", "leave", 2, 1)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", Generation: 1})
	if e := messageNext(t, c, "protocol_error", "a"); e.ErrorCode != "ipc_generation_mismatch" {
		t.Fatal("旧代次误关新连接")
	}
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a"})
	lifecycleNext(t, c, "disconnected", "a", 2, 4, 0)
	lifecycleQuit(t, c)
}

func TestIPCRetryCancelled(t *testing.T) {
	c, ln := lifecycleClient(t)
	messageConnect(t, c, ln, "a", 763, 1)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", RequestID: "leave", Generation: 1, Reconnect: &ipcclient.ReconnectPolicy{DelayMS: 100, MaxAttempts: 2}})
	lifecycleNext(t, c, "disconnected", "a", 1, 3, 0)
	retryEvent(t, c, "waiting", "leave", 1, 1)
	messageSend(t, c, ipcCommand{Cmd: "disconnect", ID: "a", Generation: 1})
	retryEvent(t, c, "cancelled", "leave", 1, 1)
	ln.SetDeadline(time.Now().Add(250 * time.Millisecond))
	if conn, err := ln.Accept(); err == nil {
		conn.Close()
		t.Fatal("取消后仍有连接")
	}
	lifecycleQuit(t, c)
}
