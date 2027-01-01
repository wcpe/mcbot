//go:build ipccompat

package ipccompat

import (
	"testing"

	"github.com/wcpe/mcbot/ipcclient"
)

func TestInventoryContract(t *testing.T) {
	c := loadContract(t)
	for _, tc := range []struct {
		valid bool
		line  string
	}{
		{true, `{"cmd":"inventory","id":"a","request_id":"q","generation":1}`},
		{true, `{"cmd":"inventory_slot","id":"a","request_id":"q","generation":1,"window_id":300,"slot":70}`},
		{true, `{"cmd":"subscribe","id":"a","request_id":"s","generation":1,"category":"inventory","subscription_id":"watch"}`},
		{false, `{"cmd":"inventory_slot","id":"a","request_id":"q","generation":1,"slot":46}`},
		{false, `{"cmd":"inventory","id":"a","request_id":"q"}`},
		{false, `{"cmd":"subscribe","id":"a","request_id":"s","category":"inventory","subscription_id":"watch"}`},
	} {
		if err := validateFrame(c.commandSchema, ipcclient.MaxCommandBytes, []byte(tc.line)); (err == nil) != tc.valid {
			t.Errorf("命令 %s 校验异常 %v", tc.line, err)
		}
	}
	const head = `{"event":"inventory","id":"a","generation":1,`
	const sub = `"category":"inventory","subscription_id":"watch",`
	const data = `"inventory":{"window_id":0,"active_window_id":0,"complete":false,"revision":1,"cursor":{"status":"unknown"},`
	for _, tc := range []struct {
		valid bool
		line  string
	}{
		{true, head + `"request_id":"q",` + data + `"kind":"snapshot","slots":[{"slot":0,"item":{"status":"unknown"}}]}}`},
		{true, head + sub + data + `"kind":"slot","slots":[{"slot":36,"item":{"status":"item","item_id":0,"count":1}}]}}`},
		{false, head + sub + data + `"kind":"snapshot"}}`},
		{false, head + sub + data + `"kind":"slot"}}`},
		{false, head + sub + data + `"kind":"slot","slots":[{"slot":36,"item":{"status":"empty","count":1}}]}}`},
		{false, head + sub + data + `"kind":"selected","selected_slot":9}}`},
	} {
		if err := validateFrame(c.eventSchema, ipcclient.MaxEventBytes, []byte(tc.line)); (err == nil) != tc.valid {
			t.Errorf("事件 %s 校验异常 %v", tc.line, err)
		}
	}
}
