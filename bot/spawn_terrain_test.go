package bot

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/wcpe/mcproto/session"
)

// 主世界底层全是水。Paper 重算时可同时计入非空气方块和流体，区段内仍只有 4096 个状态。
func TestFluidCountDoesNotDiscardOtherSections(t *testing.T) {
	packet := underCanopyChunk(763, 4)
	p := packet[8:]
	end, err := skipNBTPayload(p, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	_, n := readVarintBytes(p[end:])
	data := p[end+n:]
	if data[2] != 0 || data[3] != 0 {
		t.Fatal("需要单值空气区段作为输入")
	}
	data[3] = 80
	binary.BigEndian.PutUint16(data, 8192)
	w := chunkTerrain(packet, 763)
	if w == nil || !w.fluidAt(0, -60) {
		t.Fatal("合法流体计数导致整个区块退化为高度图")
	}
	if h, _ := w.ground(6*16+3, 67); h != 64 {
		t.Fatalf("其他区段的树下地面丢失，y=%.2f", h)
	}
	binary.BigEndian.PutUint16(data, 8193)
	if chunkTerrain(packet, 763) != nil {
		t.Fatal("明显非法的区段计数未被拒绝")
	}
}

func spawnWithoutChunk(t *testing.T) *Bot {
	t.Helper()
	b, _, _, _ := newMotionLoadedTestBot(t, 763, NewWorldStore())
	b.announceOnce = make(chan struct{})
	b.spawnCh = make(chan struct{})
	b.motionReady = false
	b.spawnSeq.Store(1)
	if err := b.applyCorrection(session.PositionCorrection{ID: 3, PlayerPose: session.PlayerPose{X: 8.5, Y: 64, Z: 8.5}}); err != nil {
		t.Fatal(err)
	}
	return b
}
func TestSpawnDoesNotFallThroughPendingGround(t *testing.T) {
	b := spawnWithoutChunk(t)
	for range 12 {
		b.physicsTick()
	}
	if b.y != 64 || b.onGround {
		t.Fatalf("重生区段迟到 600ms 后已离开服务端位置 %.4f", b.y)
	}
	var hm [256]int16
	for j := range hm {
		hm[j] = 64
	}
	b.World.SetChunk(0, 0, &hm)
	b.physicsTick()
	if b.y != 64 || !b.onGround {
		t.Fatal("地形就绪后未落地")
	}
	// 正常移动途中卸载不能沿用出生等待期。
	b.World.ForgetChunk(0, 0)
	for range 6 {
		b.physicsTick()
	}
	if b.y >= 64 || b.onGround {
		t.Fatal("已确认地形后继续使用出生等待期")
	}
}

func TestSpawnWaitBoundedForAirAndVelocity(t *testing.T) {
	b := spawnWithoutChunk(t)
	for range 26 {
		b.physicsTick()
	}
	if b.onGround || b.y >= 64 || math.IsNaN(b.y) {
		t.Fatalf("没有区块时永久悬空 %.4f", b.y)
	}
	b = spawnWithoutChunk(t)
	b.vy = -.2
	for range 6 {
		b.physicsTick()
	}
	if b.onGround || b.y >= 64 {
		t.Fatal("已有速度时不应延长等待")
	}
	b = spawnWithoutChunk(t)
	var low [256]int16
	for i := range low {
		low[i] = 59
	}
	b.World.SetChunk(0, 0, &low)
	for range 16 {
		b.physicsTick()
	}
	if b.y != 59 || !b.onGround {
		t.Fatalf("已知下落地面不应等待，y=%.3f", b.y)
	}
}

// 旧版 Paper 用 4096 个格子估算数组长度字段，单值区段实际写的是零个 long。
// 两个多值区段加 22 个单值区段时，发送缓冲区尾部恰好多出 22 个零字节。
func TestPaperSectionPaddingKeepsCaveFloor(t *testing.T) {
	packet := underCanopyChunk(763, 4)
	p := packet[8:]
	end, err := skipNBTPayload(p, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	size, n := readVarintBytes(p[end:])
	data := p[end+n : end+n+size]
	padded := func(extra int) []byte {
		b := appendTestVarint(packet[:8+end:8+end], uint64(len(data)+extra))
		b = append(b, data...)
		return append(b, make([]byte, extra)...)
	}
	for _, pad := range []int{0, 22} {
		grid := chunkTerrain(padded(pad), 763)
		if grid == nil {
			t.Fatalf("合法补零 %d 使整个区块丢失", pad)
		}
		if y, _ := grid.ground(6*16+3, 67); y != 64 {
			t.Fatalf("树下地面丢失，y=%.2f", y)
		}
	}
	wrong := padded(22)
	wrong[len(wrong)-1] = 1
	full := padded(22)
	for _, bad := range [][]byte{wrong, padded(1), padded(21), padded(23), full[:len(full)-1]} {
		if chunkTerrain(bad, 763) != nil {
			t.Fatal("不应接受未知尾部或截断包")
		}
	}
}
