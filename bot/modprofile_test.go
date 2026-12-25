package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/wcpe/mcproto/modproto"
)

func TestConnectRejectsInvalidModProfileBeforeDial(t *testing.T) {
	cases := []struct {
		name     string
		protocol int32
		profile  modproto.SimProfile
		wantErr  string
	}{
		{name: "未知加载器", protocol: 767, profile: modproto.SimProfile{Loader: "quilt"}, wantErr: "不支持"},
		{name: "非法模组标识", protocol: 763, profile: modproto.SimProfile{Loader: modproto.LoaderForge, Mods: []modproto.ModDefinition{{ID: "Bad-Mod"}}}, wantErr: "mod id"},
		{name: "通道含分隔符", protocol: 763, profile: modproto.SimProfile{Loader: modproto.LoaderNeoForge, Channels: []string{"test:sync\x00other:channel"}}, wantErr: "通道"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &Bot{Username: "validation", Protocol: tc.protocol}
			b.ModProfile(tc.profile)
			err := b.ConnectContext(context.Background(), "127.0.0.1:0")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("应在拨号前拒绝，实际错误: %v", err)
			}
		})
	}
}
