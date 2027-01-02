package bot

import (
	"bytes"
	"testing"
	"time"
)

func TestResourcePackResponseLayouts(t *testing.T) {
	for _, tc := range []struct {
		p  int32
		id byte
	}{{393, 0x1d}, {404, 0x1d}, {754, 0x21}, {764, 0x27}, {765, 0x28}, {779, 0x32}} {
		b, frames, closeBot := newWireBot(t, tc.p)
		defer closeBot()
		const decline = `{"result":1}`
		want := []byte{2, tc.id, 1}
		if tc.p >= 765 {
			if _, err := b.VanillaOp("resource_pack", []byte(decline)); err == nil {
				t.Fatalf("协议 %d 缺失资源包 UUID 仍成功", tc.p)
			}
			if _, err := b.VanillaOp("resource_pack", []byte(`{"result":1,"uuid":"00112233445566778899aabbccddeeff"}`)); err != nil {
				t.Fatal(err)
			}
			want = []byte{18, tc.id, 0, 17, 34, 51, 68, 85, 102, 119, 136, 153, 170, 187, 204, 221, 238, 255, 1}
		} else if _, err := b.VanillaOp("resource_pack", []byte(decline)); err != nil {
			t.Fatalf("协议 %d 的资源包应答无需 UUID：%v", tc.p, err)
		}
		select {
		case got := <-frames:
			if !bytes.Equal(got, want) {
				t.Fatalf("协议 %d 资源包应答 %x，期望 %x", tc.p, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("协议 %d 未收到资源包应答", tc.p)
		}
	}
}
