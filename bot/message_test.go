package bot

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestReceivedMessageComponents(t *testing.T) {
	for _, proto := range []int32{763, 767} {
		reg, err := version.NewRegistry().Load(proto)
		if err != nil {
			t.Fatal(err)
		}
		b := &Bot{Protocol: proto, conn: session.NewVersionedConn(nil, reg, proto)}
		var messages []ReceivedMessage
		b.OnMessage = func(msg ReceivedMessage) { messages = append(messages, msg) }
		var raw []byte
		if proto == 763 {
			text := `{"text":"中","extra":[{"text":"文"},{"translate":"notice","with":["甲"]}],"clickEvent":{"action":"run_command","value":"hidden"}}`
			raw = append(binary.AppendUvarint(nil, uint64(len(text))), text...)
		} else {
			raw = []byte("\x0a\x08\x00\x04text\x00\x03中\x09\x00\x05extra\x0a\x00\x00\x00\x02" +
				"\x08\x00\x04text\x00\x03文\x00\x08\x00\x09translate\x00\x06notice\x09\x00\x04with\x08\x00\x00\x00\x01\x00\x03甲\x00\x00")
		}
		b.observeMessage("system_chat", append(raw, 0))
		b.WantMessageComponent = func() bool { return true }
		b.observeMessage("action_bar", raw)
		if len(messages) != 2 || messages[0].Cursor != 1 || messages[1].Cursor != 2 ||
			messages[0].Kind != session.MessageSystem || messages[1].Kind != session.MessageActionBar ||
			messages[0].Component != nil || !json.Valid(messages[1].Component) {
			t.Fatalf("%d 原始组件或展示位置错误", proto)
		}
		for _, m := range messages {
			if m.Text != "中文notice(甲)" || m.Literal || !strings.Contains(string(messages[1].Component), "translate") {
				t.Fatal("组件正文或翻译参数丢失")
			}
		}
	}
}

func TestPlainMessageFormatting(t *testing.T) {
	for _, tc := range []struct{ raw, plain string }{
		{"\u00a7a中文\u00a7r", "中文"}, {"§x§1§2§3§4§5§6色", "色"}, {"保留§z和§", "保留§z和§"}, {"", ""},
		{"保留`abc`", "保留`abc`"},
	} {
		if got := plainMessageText(tc.raw); got != tc.plain {
			t.Errorf("格式码处理错误 %q", got)
		}
	}
}
