package bot

import (
	"testing"

	"github.com/wcpe/mcproto/modproto"
)

func TestStartModConfiguration(t *testing.T) {
	type sentPayload struct {
		channel string
		data    []byte
	}
	tests := []struct {
		name    string
		profile modproto.SimProfile
		want    bool
	}{
		{name: "无画像", profile: modproto.SimProfile{}, want: false},
		{name: "Forge 登录态已协商", profile: modproto.SimProfile{Loader: modproto.LoaderForge}, want: false},
		{name: "Fabric 通道同步", profile: modproto.SimProfile{Loader: modproto.LoaderFabric, Channels: []string{"test:sync"}}, want: true},
		{name: "NeoForge 注册查询", profile: modproto.SimProfile{Loader: modproto.LoaderNeoForge}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := &Bot{}
			if test.profile.Loader != "" || len(test.profile.Channels) > 0 {
				b.ModProfile(test.profile)
			}
			var sent []sentPayload
			err := b.startModConfiguration(func(channel string, payload []byte) error {
				sent = append(sent, sentPayload{channel: channel, data: append([]byte(nil), payload...)})
				return nil
			})
			if err != nil {
				t.Fatalf("首发协商失败: %v", err)
			}
			if !test.want {
				if len(sent) != 0 {
					t.Fatalf("不应发包: %+v", sent)
				}
				return
			}
			if len(sent) != 1 || sent[0].channel != modproto.RegisterChannel {
				t.Fatalf("首发包不符: %+v", sent)
			}
			if test.profile.Loader == modproto.LoaderFabric {
				channels := modproto.ParseChannelRegistration(sent[0].data)
				found := false
				for _, channel := range channels {
					if channel == "test:sync" {
						found = true
					}
				}
				if !found {
					t.Fatalf("Fabric 同步缺自定义通道: %v", channels)
				}
			}
			if test.profile.Loader == modproto.LoaderNeoForge && len(sent[0].data) == 0 {
				t.Fatal("NeoForge 注册查询为空")
			}
		})
	}
}
