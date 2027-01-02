//go:build realvanilla

package e2e

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/version"
)

// TestRealVanillaSession 只连本地独立的原版服。外部启动器必须在服务端观察到本轮
// 上行聊天后才从控制台发送另一条回执。客户端自身的消息回显不能触发成功。
func TestRealVanillaSession(t *testing.T) {
	port, err := strconv.ParseUint(os.Getenv("MCBOT_REAL_PORT"), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("需要本轮服务端的 MCBOT_REAL_PORT")
	}
	p, err := strconv.ParseInt(os.Getenv("MCBOT_REAL_PROTOCOL"), 10, 32)
	expected, ok := version.Resolve(os.Getenv("MCBOT_REAL_VERSION"))
	if err != nil || !ok || expected != int32(p) {
		t.Fatal("MCBOT_REAL_VERSION 和 MCBOT_REAL_PROTOCOL 必须匹配稳定正式版")
	}
	nonce := os.Getenv("MCBOT_REAL_NONCE")
	if !regexp.MustCompile("^[0-9a-f]{16}$").MatchString(nonce) {
		t.Fatal("MCBOT_REAL_NONCE 须为本轮生成的 16 位十六进制标识")
	}
	var logins atomic.Int32
	type change struct {
		x, y, z int32
		state   int64
	}
	blocks := make(chan change, 64)
	received := make(chan bot.ReceivedMessage, 1)
	b := &bot.Bot{
		Username: "MatrixBot",
		Protocol: int32(p),
		Entities: bot.NewEntityTracker(), World: bot.NewWorldStore(), Inventory: bot.NewInventoryTracker(),
		OnBlockChange: func(x, y, z int32, state int64) {
			select {
			case blocks <- change{x, y, z, state}:
			default:
			}
		},
		ViewDistance: 3,
		OnLogin:      func() { logins.Add(1) },
		OnMessage: func(m bot.ReceivedMessage) {
			if strings.Contains(m.Text, "mcbot-ok-"+nonce) {
				select {
				case received <- m:
				default:
				}
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	connected := time.Now()
	if err := b.ConnectContext(ctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		t.Fatalf("协议 %d 登录或配置失败：%v", p, err)
	}
	loginMS := time.Since(connected).Milliseconds()
	done := make(chan error, 1)
	go func() { done <- b.Run() }()
	defer b.Close()
	if logins.Load() != 1 {
		t.Fatal("登录通知次数错误")
	}
	select {
	case <-b.Spawned():
	case err := <-done:
		t.Fatalf("出生前断线：%v", err)
	case <-time.After(25 * time.Second):
		t.Fatal("未收到首次位置校正")
	}
	if b.SpawnEventSeq() != 1 || b.State().PoseSeq == 0 {
		t.Fatal("出生轮次或位置确认错误")
	}
	// 留出客户端加载确认与首批区块的处理时间，之后的判定使用对端回执。
	select {
	case err := <-done:
		t.Fatalf("出生后断线：%v", err)
	case <-time.After(time.Second):
	}
	x, y, z := b.Position()
	if err := b.SendPositionLook(x+0.125, y, z, 37, 12); err != nil {
		t.Fatal(err)
	}
	if err := b.SetHeldItem(4); err != nil {
		t.Fatal(err)
	}
	// 先发通道包和无副作用命令，随后由服务端处理聊天来确认连接仍然可用。
	if err := b.SendPayload("matrix:probe", []byte(nonce)); err != nil {
		t.Fatal(err)
	}
	if err := b.Command("list"); err != nil {
		t.Fatal(err)
	}
	if err := b.Chat("mcbot-check-" + nonce); err != nil {
		t.Fatal(err)
	}
	// 真服根据刚收到的移动包，在相邻两格放置玻璃，并发放三块石头、召唤一头牛。
	// 必须在追踪表中确认其位置与生命值，并收到攻击后的服务端状态变化。
	bx, by, bz := int32(math.Floor(x+.125))+2, int32(math.Floor(y)), int32(math.Floor(z))
	var groundOK, blockOK, inventoryOK, damaged bool
	var stoneSlot int16
	var cow bot.Entity
	var hit time.Time
	deadline := time.NewTimer(22 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for !damaged || !blockOK || !inventoryOK || !groundOK {
		select {
		case err := <-done:
			t.Fatalf("状态验收时断线 %v", err)
		case <-deadline.C:
			ground, known := b.World.GroundY(x+.125, z)
			t.Fatalf("协议 %d 状态超时 ground=%t/%t/%.2f dy=%.2f block=%t inventory=%t cow=%t health=%.2f known=%t damaged=%t entities=%d own=%t world=%t", p, groundOK, known, ground, y-ground, blockOK, inventoryOK, cow.ID != 0, cow.Health, cow.HealthKnown, damaged, b.Entities.Count(), b.HasOwnEntityID(), b.State().Dimension != "")
		case e := <-blocks:
			if e.x == bx && e.y == by && e.z == bz && e.state > 0 {
				blockOK = true
			}
		case <-ticker.C:
			ground, known := b.World.GroundY(x+.125, z)
			groundOK = known && math.Abs(ground-y) <= 3
			_, _, slots, _, _ := b.Inventory.Window(0)
			for slot, item := range slots {
				id, ok := bot.ItemID(item)
				count, hasCount := bot.ItemCount(item)
				if ok && id == 1 && hasCount && count == 3 {
					inventoryOK = true
					stoneSlot = slot
				}
			}
			if hit.IsZero() {
				b.Entities.Range(func(e *bot.Entity) {
					if e.TypeName == "cow" && !e.Dead && math.Abs(e.X-x-.125) < 1.5 && math.Abs(e.Z-z-1.5) < 1.5 && math.Abs(e.Y-y) < 3 {
						cow = *e
					}
				})
				if cow.ID != 0 && cow.HealthKnown && cow.Health > 0 {
					hit = time.Now()
					if err := b.SwingArm(); err != nil {
						t.Fatal(err)
					}
					if err := b.Attack(cow.ID); err != nil {
						t.Fatal(err)
					}
				}
			} else if after, ok := b.Entities.Get(cow.ID); ok && after.HealthKnown && after.Health < cow.Health {
				if !damaged {
					t.Logf("server_effect login_ms=%d attack_ms=%d hp_before=%.2f hp_after=%.2f", loginMS, time.Since(hit).Milliseconds(), cow.Health, after.Health)
				}
				damaged = true
			}
		}
	}
	// 只在确实收到石头后交换到另一快捷栏。外部启动器还要核对服务端存档。
	target := int8(7)
	if stoneSlot == 43 {
		target = 8
	}
	if err := b.SwapHotbar(0, stoneSlot, target); err != nil {
		t.Fatal(err)
	}
	t.Logf("swap_request from=%d hotbar=%d", stoneSlot, target)
	// 玻璃在生存模式下能徒手破坏。只接受服务端在同一坐标明确下发的空气更新。
	if err := b.DigContext(ctx, bx, by, bz, 4, time.Second); err != nil {
		t.Fatal(err)
	}
	waitBreak := time.NewTimer(8 * time.Second)
	defer waitBreak.Stop()
dig:
	for {
		select {
		case e := <-blocks:
			if e.x == bx && e.y == by && e.z == bz && e.state == 0 {
				t.Log("server_block_removed")
				break dig
			}
		case <-waitBreak.C:
			t.Fatal("挖掘后未收到对应空气更新")
		case err := <-done:
			t.Fatalf("挖掘期间断开 %v", err)
		}
	}
	// 生存模式的首次能力同步应来自服务端，零值本身不能证明已收到能力包。
	if _, flying, known := b.Abilities(); !known || flying {
		t.Fatal("未同步生存模式飞行状态")
	}
	t.Log("server_abilities")
	if !b.HasOwnEntityID() || b.State().Dimension == "" {
		t.Fatal("未解析自身编号或维度")
	}
	select {
	case m := <-received:
		if m.Cursor == 0 || m.SpawnRound != 1 || m.Filtered {
			t.Fatal("消息游标或轮次无效")
		}
	case err := <-done:
		t.Fatalf("收到服务端回执前断线：%v", err)
	case <-time.After(45 * time.Second):
		t.Fatal("未收到本轮服务端回执")
	}
	if !b.IsSpawned() || b.SpawnEventSeq() != 1 {
		t.Fatal("验收期间发生额外出生轮次")
	}
	b.Close()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("未主动正常断开：%v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("收包循环未退出")
	}
	t.Logf("协议 %d 登录、出生、移动、区块、方块、背包、实体受击、切槽、通道发包、命令、双向消息与主动离场完成", p)
}
