//go:build ipccompat

package ipccompat

import (
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestReconnectSchema(t *testing.T) {
	c := loadContract(t)
	const leave = `{"cmd":"disconnect","id":"a","request_id":"leave","generation":1,"reconnect":`
	for _, line := range []string{
		leave + `{"max_attempts":2,"delay_ms":30000}}`,
		`{"cmd":"spawn","id":"a","request_id":"s","addr":"example.invalid:25565","username":"Demo","lifecycle_events":true,"reconnect":{"max_attempts":1}}`,
		`{"cmd":"subscribe","id":"a","request_id":"s","category":"message","subscription_id":"feed","restore":true}`,
	} {
		if err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	for i, line := range []string{leave + `{}}`, leave + `{"max_attempts":0}}`, leave + `{"max_attempts":11}}`, leave + `{"max_attempts":1,"delay_ms":-1}}`, `{"cmd":"ping","restore":true}`, `{"cmd":"disconnect","id":"a","request_id":"leave","reconnect":{"max_attempts":1}}`} {
		if validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(line)) == nil {
			t.Fatalf("错误命令 %d 通过校验", i)
		}
	}
	const phase = `{"event":"reconnect","id":"a","request_id":"leave","generation":2,"attempt":1,`
	for _, body := range []string{`"status":"waiting"}`, `"status":"connecting"}`, `"status":"completed","terminal":true,"reason":"spawned"}`, `"status":"failed","terminal":true,"reason":"CONNECT_FAILED","error_code":"RECONNECT_EXHAUSTED"}`} {
		c.event(t, []byte(phase+body))
	}
	for _, body := range []string{`"status":"completed"}`, `"status":"waiting","terminal":true}`, `"status":"cancelled","reason":"disconnect","terminal":true}`} {
		if validateFrame(c.eventSchema, ipcclient.MaxEventBytes, []byte(phase+body)) == nil {
			t.Fatal("重连错误终态通过校验")
		}
	}
}
