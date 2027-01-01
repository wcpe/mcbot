//go:build fullcodecs

package bot

import (
	"testing"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/genproto"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestGeneratedMovementIsLinked(t *testing.T) {
	for _, p := range data.Versions {
		if _, ok := genproto.Lookup(p, "toClient", "keep_alive"); !ok {
			t.Errorf("协议 %d 缺失静态包", p)
		}
	}
	reg := version.NewRegistry()
	for _, p := range []int32{107, 340, 404, 754, 763, 768, 774, 775, 776} {
		r, err := reg.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		v := session.NewVersionedConn(nil, r, p)
		decoded, ok := v.DecodeTypedClientbound("rel_entity_move", []byte{42, 16, 0, 0, 0, 0, 0, 1})
		move, typed := decoded.(genproto.RelMove)
		if !ok || !typed {
			t.Fatalf("%d 类型化实体移动未链接", p)
		}
		id, dx, _, _, ground := move.RelMoveFields()
		if id != 42 || dx != 4096 || !ground {
			t.Errorf("%d 解码错误", p)
		}
	}
}
