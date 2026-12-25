package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/wcpe/mcproto/session"
)

// newOnlineModeAuthenticatorFromEnv 构造正版验证器。
// 凭据只从环境变量读取，避免进入 JianManager JSON、日志或场景文件。
func newOnlineModeAuthenticatorFromEnv() (*session.SessionServerAuthenticator, error) {
	accessToken := strings.TrimSpace(firstNonEmptyEnv("MCBOT_ONLINE_ACCESS_TOKEN", "MCBOT_ACCESS_TOKEN"))
	if accessToken == "" {
		return nil, fmt.Errorf("缺少 MCBOT_ONLINE_ACCESS_TOKEN")
	}
	profileText := strings.TrimSpace(firstNonEmptyEnv("MCBOT_ONLINE_SELECTED_PROFILE", "MCBOT_SELECTED_PROFILE"))
	profileText = strings.ReplaceAll(profileText, "-", "")
	if len(profileText) != 32 {
		return nil, fmt.Errorf("MCBOT_ONLINE_SELECTED_PROFILE 必须是 32 位十六进制 UUID")
	}
	profileBytes, err := hex.DecodeString(profileText)
	if err != nil {
		return nil, fmt.Errorf("MCBOT_ONLINE_SELECTED_PROFILE 不是有效 UUID: %w", err)
	}
	var profile [16]byte
	copy(profile[:], profileBytes)
	return &session.SessionServerAuthenticator{
		AccessToken:     accessToken,
		SelectedProfile: profile,
		Endpoint:        strings.TrimSpace(os.Getenv("MCBOT_SESSION_JOIN_ENDPOINT")),
	}, nil
}

func firstNonEmptyEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}
