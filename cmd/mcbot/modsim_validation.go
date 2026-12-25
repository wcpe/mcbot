package main

import (
	"fmt"
	"strings"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
)

// parseModProfile 在起连接前只解析一次，校验和实际宣告共用同一份画像。
func parseModProfile(loader, mods, channels string) (*modproto.SimProfile, error) {
	loader = strings.ToLower(strings.TrimSpace(loader))
	if loader == "" {
		if strings.TrimSpace(mods) != "" || strings.TrimSpace(channels) != "" {
			return nil, fmt.Errorf("使用 -mods 或 -modchannels 时必须指定 -modsim")
		}
		return nil, nil
	}
	profile := &modproto.SimProfile{Loader: modproto.LoaderKind(loader)}
	for _, id := range strings.Split(mods, ",") {
		if id = strings.TrimSpace(id); id != "" {
			profile.Mods = append(profile.Mods, modproto.ModDefinition{ID: id, Version: "1.0.0"})
		}
	}
	seen := make(map[string]bool)
	for _, ch := range strings.Split(channels, ",") {
		if ch = strings.TrimSpace(ch); ch != "" && !seen[ch] {
			profile.Channels = append(profile.Channels, ch)
			seen[ch] = true
		}
	}
	if err := bot.ValidateModProfile(*profile); err != nil {
		return nil, err
	}
	return profile, nil
}
