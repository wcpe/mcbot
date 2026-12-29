package bot

import (
	"encoding/binary"
	"net"
	"slices"
	"testing"

	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

// 按客户端线格式构造老版本 JSON 组件和新版本匿名 NBT 字符串，不依赖客户端编码器。
func TestSystemMessageLiteralComponents(t *testing.T) {
	for _, protocol := range []int32{763, 764, 765, 767, 774} {
		reg, err := version.NewRegistry().Load(protocol)
		if err != nil {
			t.Fatal(err)
		}
		local, peer := net.Pipe()
		conn := session.NewConn(local, 4)
		b := &Bot{Protocol: protocol, conn: session.NewVersionedConn(conn, reg, protocol)}
		var seen []string
		b.OnSystemMessage = func(s string) { seen = append(seen, s) }
		var body []byte
		if protocol < 765 {
			payload := `{"text":"编号 ","extra":[{"text":"三","hoverEvent":{"action":"show_text","contents":"忽略"}}]}`
			body = append(binary.AppendUvarint(nil, uint64(len(payload))), payload...)
		} else {
			payload := "编号 三"
			body = append(binary.BigEndian.AppendUint16([]byte{8}, uint16(len(payload))), payload...)
		}
		b.observeSystemMessage(append(body, 1))
		b.observeSystemMessage(body[:len(body)-1])
		b.observeSystemMessage(append(body, 0))
		conn.Close()
		peer.Close()
		if !slices.Equal(seen, []string{"编号 三"}) {
			t.Fatalf("协议 %d 只应观察到一次普通文本，实际 %d", protocol, len(seen))
		}
	}
}
