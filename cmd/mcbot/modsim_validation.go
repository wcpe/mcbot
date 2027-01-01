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

// 原始 IPC 数组不能用逗号拼接重解析，否则一个非法名称可能拆成两项有效声明。
func spawnProfile(c ipcCommand) (*modproto.SimProfile, error) {
	if (c.Loader == "" || c.Loader == "vanilla") && len(c.Mods) == 0 && len(c.ModChannels) == 0 {
		return nil, nil
	}
	if c.Loader == "" || len(c.Mods) > 256 || len(c.ModChannels) > 256 {
		return nil, fmt.Errorf("画像不完整或超限")
	}
	p := modproto.SimProfile{Loader: modproto.LoaderKind(c.Loader)}
	if !bot.SupportsModProfile(c.EffectiveGameProtocol(), p.Loader) {
		return nil, fmt.Errorf("当前版本无法发送此画像")
	}
	for _, mod := range c.Mods {
		if len(mod) > 128 {
			return nil, fmt.Errorf("模组名称过长")
		}
		p.Mods = append(p.Mods, modproto.ModDefinition{ID: mod, Version: "1.0.0"})
	}
	for _, ch := range c.ModChannels {
		if !validPayloadChannel(ch) {
			return nil, fmt.Errorf("无效频道")
		}
		p.Channels = append(p.Channels, ch)
	}
	if err := bot.ValidateModProfile(p); err != nil {
		return nil, err
	}
	if len(modproto.ChannelRegistration(modproto.ChannelsForLoader(p))) > 32767 {
		return nil, fmt.Errorf("频道列表过长")
	}
	return &p, nil
}
