package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/testkit"
)

func TestOnlineModeAuthenticatorFromMockHTTP(t *testing.T) {
	var request map[string]string
	httpServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("session join 请求方法或类型错误: %s %s", req.Method, req.Header.Get("Content-Type"))
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Fatalf("session join JSON 解码失败: %v", err)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer httpServer.Close()
	t.Setenv("MCBOT_ONLINE_ACCESS_TOKEN", "mock-access-token")
	t.Setenv("MCBOT_ONLINE_SELECTED_PROFILE", "00112233-4455-6677-8899-aabbccddeeff")
	t.Setenv("MCBOT_SESSION_JOIN_ENDPOINT", httpServer.URL)
	authenticator, err := newOnlineModeAuthenticatorFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := authenticator.JoinServer("mock-server-hash"); err != nil {
		t.Fatalf("mock session join 失败: %v", err)
	}
	if request["accessToken"] != "mock-access-token" || request["serverId"] != "mock-server-hash" {
		t.Fatalf("session join 请求字段错误: %+v", request)
	}
	if request["selectedProfile"] != "00112233445566778899aabbccddeeff" {
		t.Fatalf("selectedProfile 未规范化: %q", request["selectedProfile"])
	}
}

func TestOnlineModeBotConnectWithMockMinecraftAndHTTP(t *testing.T) {
	minecraft := &testkit.MockServer{Addr: "127.0.0.1:0", OnlineMode: true}
	if err := minecraft.Listen(); err != nil {
		t.Fatal(err)
	}
	defer minecraft.Close()
	joined := make(chan map[string]string, 1)
	httpServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatalf("session join JSON 解码失败: %v", err)
		}
		joined <- body
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer httpServer.Close()
	authenticator := &session.SessionServerAuthenticator{
		AccessToken:     "mock-access-token",
		SelectedProfile: [16]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
		Endpoint:        httpServer.URL,
	}
	b := &bot.Bot{Username: "OnlineBot", Protocol: 763, OnlineMode: authenticator}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.ConnectContext(ctx, minecraft.BoundAddr().String()); err != nil {
		t.Fatalf("online-mode Bot 连接失败: %v", err)
	}
	defer b.Close()
	select {
	case body := <-joined:
		if strings.TrimSpace(body["serverId"]) == "" {
			t.Fatalf("缺少 serverId: %+v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mock HTTP 未收到 session join")
	}
}

func TestOnlineModeAuthenticatorRejectsMissingCredentials(t *testing.T) {
	t.Setenv("MCBOT_ONLINE_ACCESS_TOKEN", "")
	t.Setenv("MCBOT_ACCESS_TOKEN", "")
	t.Setenv("MCBOT_ONLINE_SELECTED_PROFILE", "00112233445566778899aabbccddeeff")
	if _, err := newOnlineModeAuthenticatorFromEnv(); err == nil || !strings.Contains(err.Error(), "ACCESS_TOKEN") {
		t.Fatalf("缺少令牌应拒绝，得到 %v", err)
	}
}
