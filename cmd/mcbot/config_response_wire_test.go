package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/mcbot/bot"
)

// 独立对端按 763 的线格式写包和读取命令，不调用被测的字段解析器或 mcproto 编码器。
func sendResponseFrame(t *testing.T, p *batchPeer, id byte, body []byte) {
	t.Helper()
	frame := binary.AppendUvarint(nil, uint64(1+len(body)))
	frame = append(frame, id)
	frame = append(frame, body...)
	if _, err := p.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func sendResponsePayload(t *testing.T, p *batchPeer, channel, body string) {
	t.Helper()
	data := append(binary.AppendUvarint(nil, uint64(len(channel))), channel...)
	sendResponseFrame(t, p, 0x17, append(data, body...))
}

func receiveResponseCommand(t *testing.T, p *batchPeer, wantSlot byte) []string {
	t.Helper()
	var slots []byte
	for {
		f := configFrame(t, p.r)
		if len(f) == 0 {
			t.Fatal("读取请求前连接已关闭")
		}
		switch f[0] {
		case 0x28:
			if len(f) != 3 || f[1] != 0 {
				t.Fatal("槽位帧格式错误")
			}
			slots = append(slots, f[2])
		case 0x04:
			if wantSlot == 0 && len(slots) != 0 || wantSlot != 0 && !bytes.Equal(slots, []byte{wantSlot}) {
				t.Fatalf("对端观察到的槽位 %v，期望 %d", slots, wantSlot)
			}
			n, k := binary.Uvarint(f[1:])
			if k <= 0 || n > 256 || int(n)+k+1 > len(f) {
				t.Fatal("命令长度不合法")
			}
			return strings.Fields(string(f[1+k : 1+k+int(n)]))
		}
	}
}

func TestResponseWireTwoBots(t *testing.T) {
	source, err := os.ReadFile("testdata/responses.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// 直接运行随库分发的双 Bot 夹具。两边都下发出生位置后才读取屏障后的请求。
	f := startBatchDocument(t, string(source), ".yaml")
	peers := []*batchPeer{f.accept(t), f.accept(t)}
	if peers[0].name == peers[1].name {
		t.Fatal("登录身份重复")
	}
	for _, p := range peers {
		if p.name != "Reader1" && p.name != "Reader2" {
			t.Fatal("双 Bot 夹具身份不符")
		}
		p.spawn(t)
	}
	ids := make([]string, 2)
	for i, p := range peers {
		cmd := receiveResponseCommand(t, p, 0)
		if len(cmd) != 3 || cmd[0] != "example" || cmd[1] != "list" {
			t.Fatal("首个请求不符")
		}
		ids[i] = cmd[2]
	}
	if ids[0] == ids[1] {
		t.Fatal("两个请求的关联标识相同")
	}
	for i, p := range peers {
		foreign := fmt.Sprintf(`{"requestId":%q,"status":"ready","ok":true,"items":[{"id":"wrong","slot":8}]}`, ids[1-i])
		sendResponsePayload(t, p, "demo:reply", foreign)
		sendResponsePayload(t, p, "demo:other", strings.Replace(foreign, ids[1-i], ids[i], 1))
		sendResponsePayload(t, p, "demo:reply", fmt.Sprintf(`{"requestId":%q,"status":"pending"}`, ids[i]))
	}
	for _, i := range []int{1, 0} {
		p := peers[i]
		n := p.name[len(p.name)-1] - '0'
		raw := fmt.Sprintf(`{"requestId":%q,"status":"ready","ok":true,"items":[{"id":"opt%d","slot":%d},{"id":"unused","slot":0}]}`, ids[i], n, n+2)
		sendResponsePayload(t, p, "demo:reply", raw)
		sendResponsePayload(t, p, "demo:reply", strings.Replace(raw, fmt.Sprintf("opt%d", n), "duplicate", 1))
		cmd := receiveResponseCommand(t, p, n+2)
		if len(cmd) != 4 || strings.Join(cmd[:3], " ") != fmt.Sprintf("example choose opt%d", n) || cmd[3] == ids[i] {
			t.Fatal("后续请求没有使用本连接首个匹配的选项")
		}
		for _, item := range []struct {
			token   string
			overlay byte
			value   string
		}{
			{ids[i], 0, "late"}, {cmd[3], 1, "overlay"}, {cmd[3], 0, fmt.Sprintf("receipt%d", n)},
		} {
			raw := fmt.Sprintf(`{"text":"%s ","extra":[{"text":"%s"}]}`, item.token, item.value)
			body := append(binary.AppendUvarint(nil, uint64(len(raw))), raw...)
			sendResponseFrame(t, p, 0x64, append(body, item.overlay))
		}
		if strings.Join(receiveResponseCommand(t, p, 0), " ") != fmt.Sprintf("example submit receipt%d", n) {
			t.Fatal("服务端没有收到本玩家的确认字段")
		}
	}
	for _, p := range peers {
		p.expectSlots(t)
	}
	f.expectDone(t, "")
}

func TestResponseWireWrongChannelAndDisconnect(t *testing.T) {
	for _, drop := range []bool{false, true} {
		f := startBatchFixture(t, launchDocument(`{"name":"g","usernames":["A"],"reconnectAttempts":1}`, strings.Replace(responseQuery, "200", "600", 1)+","+responsePick, 1))
		p := f.accept(t)
		p.spawn(t)
		cmd := receiveResponseCommand(t, p, 0)
		if len(cmd) != 2 {
			t.Fatal("请求未发出")
		}
		sendResponsePayload(t, p, "wrong:channel", fmt.Sprintf(`{"requestId":%q,"status":"ready","items":[{"slot":3}]}`, cmd[1]))
		if drop {
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			f.expectDone(t, "DISCONNECTED")
		} else {
			p.expectSlots(t)
			f.expectDone(t, "RESPONSE_TIMEOUT")
		}
	}
}

func TestResponseWireBlock(t *testing.T) {
	f := startBatchFixture(t, launchDocument(`{"name":"g","usernames":["A"]}`, `
	{"id":"change","type":"wait_response","source":"block_change","request":"/observe",
	 "match":[{"field":"x","equals":2}],"capture":[{"field":"state","name":"slot","type":"integer"}]},`+responsePick, 1))
	p := f.accept(t)
	p.spawn(t)
	if strings.Join(receiveResponseCommand(t, p, 0), " ") != "observe" {
		t.Fatal("缺少触发动作")
	}
	for _, x := range []uint64{3, 2} {
		body := binary.BigEndian.AppendUint64(nil, x<<38|65)
		sendResponseFrame(t, p, 0x0a, append(body, byte(x+1)))
	}
	p.expectSlots(t, 3)
	f.expectDone(t, "")
}

func TestResponseCLIRedaction(t *testing.T) {
	bin := buildIPCTestBinary(t)
	raw := controlDocument(responseQuery + "," + responsePick)
	path := filepath.Join(t.TempDir(), privateProbe+".json")
	writeScenarioFixture(t, path, strings.Replace(raw, "items[0].slot", privateProbe, 1))
	report := configResult(t, startProcessProbe(t, bin, "validate", path, "--json"), 2)
	if !strings.Contains(report.At, ".capture[0].field") {
		t.Fatal("无效选择器未定位")
	}

	// 在真实进程中触发字段类型错误，诊断只应显示配置位置。
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	raw = strings.Replace(raw, "127.0.0.1:25565", ln.Addr().String(), 1)
	writeScenarioFixture(t, path, strings.Replace(raw, `"timeoutMs":200`, `"timeoutMs":3000`, 1))
	process := startProcessProbe(t, bin, "run", path, "--json")
	conn, reader := acceptConfigClient(t, ln, "DemoBot")
	p := &batchPeer{Conn: conn, r: reader}
	p.spawn(t)
	request := receiveResponseCommand(t, p, 0)
	if len(request) != 2 || request[1] == "" {
		t.Fatal("未收到关联请求")
	}
	sendResponsePayload(t, p, "demo:reply", fmt.Sprintf(`{"requestId":%q,"status":"ready","items":[{"slot":%q}]}`, request[1], privateProbe))
	p.expectSlots(t)
	result := configResult(t, process, 1)
	if result.Code != "RESPONSE_TYPE" || result.At != "$.scenario.steps[0].capture[0].type" ||
		strings.Contains(process.out.String(), request[1]) || strings.Contains(process.diag.String(), request[1]) {
		t.Fatal("运行时错误位置不符或回显了关联标识")
	}
}

func BenchmarkResponseUnmatched(b *testing.B) {
	in := newResponseInbox(1)
	client := &bot.Bot{}
	in.attach(client, map[string]*responsePlan{"q": {Source: "payload", Channel: "demo:reply"}})
	data := []byte(`{"requestId":"fixture"}`)
	b.ReportAllocs()
	for b.Loop() {
		client.OnPayload("demo:other", data)
	}
}
