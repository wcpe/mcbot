package e2e

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
	"github.com/wcpe/mcproto/version"
)

// TestInventoryOperationsWireShape 背包长尾操作字节级验证：
// 拖拽分堆组合序列/合成请求/交易选择/附魔选择的上行包 id 序列
// 与字段字节须符合 763 协议形态——服务端（testkit 帧观察钩子）断言。
func TestInventoryOperationsWireShape(t *testing.T) {
	var mu sync.Mutex
	frames := make([][]byte, 0, 32)
	srv := &testkit.MockServer{
		Addr: "127.0.0.1:0",
		OnServerboundFrame: func(_ net.Conn, frame []byte) {
			cp := make([]byte, len(frame))
			copy(cp, frame)
			mu.Lock()
			frames = append(frames, cp)
			mu.Unlock()
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	b := &bot.Bot{Username: "inv1", Protocol: 763, SharedReg: version.NewRegistry()}
	if err := b.Connect(srv.BoundAddr().String()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run() }()
	defer func() { b.Close(); <-done }()
	time.Sleep(300 * time.Millisecond)

	// 记录起点——此前帧（宣告/心跳）不计入断言
	mu.Lock()
	start := len(frames)
	mu.Unlock()

	// 1. 拖拽分堆（右键拖拽 3 格）: start(-999,btn4) → 3×add(btn5) → end(-999,btn6)
	if err := b.DragSplit(1, []int16{10, 11, 12}, true); err != nil {
		t.Fatalf("DragSplit: %v", err)
	}
	// 2. 合成请求（763 string 配方标识）
	if err := b.CraftRecipe(1, "minecraft:torch", false); err != nil {
		t.Fatalf("CraftRecipe: %v", err)
	}
	// 3. 交易选择
	if err := b.SelectTrade(2); err != nil {
		t.Fatalf("SelectTrade: %v", err)
	}
	// 4. 附魔选择
	if err := b.EnchantItem(1, 1); err != nil {
		t.Fatalf("EnchantItem: %v", err)
	}
	time.Sleep(500 * time.Millisecond)

	mu.Lock()
	ops := frames[start:]
	mu.Unlock()

	// 763 serverbound play 包 id：window_click=0x0b craft_recipe_request=0x1b
	// select_trade=0x26 enchant_item=0x0a（探针实证值）
	type expect struct {
		id    byte
		desc  string
	}
	expects := []expect{
		{0x0b, "drag start"},
		{0x0b, "drag add1"},
		{0x0b, "drag add2"},
		{0x0b, "drag add3"},
		{0x0b, "drag end"},
		{0x1b, "craft recipe"},
		{0x26, "select trade"},
		{0x0a, "enchant item"},
	}
	if len(ops) < len(expects) {
		t.Fatalf("操作帧数 %d < 期望 %d", len(ops), len(expects))
	}
	// 帧首字节为包 id varint（短 id 单字节）
	for i, ex := range expects {
		if ops[i][0] != ex.id {
			t.Errorf("帧 %d（%s）id %#x != 期望 %#x", i, ex.desc, ops[i][0], ex.id)
		}
	}
	// 拖拽语义字节级抽查：start 帧 slot=-999（i16 big-endian 0xFFFF? -999=0xFC19）
	// window_click 763 布局：windowId u8 | stateId varint | slot i16 | button i8 | mode varint
	// start 帧：windowId=1, slot bytes 应含 -999=0xFC19, button=4, mode=5
	st := ops[0]
	if len(st) < 8 {
		t.Fatalf("drag start 帧过短: %x", st)
	}
	// slot i16 在 windowId(1B)+stateId varint(1B for 0)+id(1B) 之后——
	// 布局：id|windowId|stateId|slot(2B)|button|mode
	// id=0x0b windowId=0x01 stateId=0x00 slot=0xFC 0x19 button=0x04 mode=0x05
	if st[1] != 0x01 || st[3] != 0xFC || st[4] != 0x19 || st[5] != 0x04 || st[6] != 0x05 {
		t.Errorf("drag start 字节形态异常: %x（期望 windowId=1 slot=-999 button=4 mode=5）", st)
	}
	// add1 帧：slot=10 button=5 mode=5
	ad := ops[1]
	if ad[5] != 0x05 || ad[6] != 0x05 {
		t.Errorf("drag add 字节形态异常: %x（期望 button=5 mode=5）", ad)
	}
	if ad[3] != 0x00 || ad[4] != 0x0a {
		t.Errorf("drag add slot!=10: %x", ad)
	}
	// craft recipe 帧：含字符串 minecraft:torch
	cr := ops[5]
	needle := []byte("minecraft:torch")
	found := false
	for i := 0; i+len(needle) <= len(cr); i++ {
		if string(cr[i:i+len(needle)]) == string(needle) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("craft 帧缺配方标识符: %x", cr)
	}
	// select trade：varint 2
	if ops[6][len(ops[6])-1] != 0x02 {
		t.Errorf("select trade 索引字节异常: %x", ops[6])
	}
}
