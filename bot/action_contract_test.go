package bot

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestActionReadinessFollowsWorldAndConnection(t *testing.T) {
	b := &Bot{World: NewWorldStore()}
	if got := b.ActionReadiness(); got != (ActionReadiness{}) {
		t.Fatalf("尚未连接就绪 %+v", got)
	}
	b.closed = make(chan struct{})
	b.onGround = true
	waiting := ActionReadiness{Play: true}
	if got := b.ActionReadiness(); got != waiting {
		t.Fatalf("未收到位置时应等待 %+v", got)
	}
	b.motionReady = true
	if got := b.ActionReadiness(); !got.CanWalk || !got.CanJump || !b.Jump() {
		t.Fatalf("落地后应能移动和跳跃 %+v", got)
	}
	if got := b.ActionReadiness(); !got.CanWalk || got.CanJump || b.Jump() {
		t.Fatalf("空中应拒绝二次跳跃 %+v", got)
	}
	b.onGround = true
	b.healthKnown, b.health = true, 0
	if got := b.ActionReadiness(); got != waiting || b.Jump() {
		t.Fatalf("死亡后不能继续移动 %+v", got)
	}
	b.resetWorld()
	if got := b.ActionReadiness(); got != waiting {
		t.Fatalf("切换世界后残留旧移动能力 %+v", got)
	}
	b.configuring.Store(true)
	if got := b.ActionReadiness(); got != (ActionReadiness{}) {
		t.Fatalf("重新配置时不应报告 play 就绪 %+v", got)
	}
	b.configuring.Store(false)
	close(b.closed)
	if got := b.ActionReadiness(); got != (ActionReadiness{}) {
		t.Fatalf("断开后残留动作能力 %+v", got)
	}
}

func TestActionRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		in   ActionRequest
		code string
	}{
		{name: "未知动作", in: ActionRequest{Kind: "unknown"}, code: ActionErrorUnsupported},
		{name: "非法坐标", in: ActionRequest{Kind: ActionMove, X: math.NaN()}, code: ActionErrorInvalidArgument},
		{name: "非法视角", in: ActionRequest{Kind: ActionLook, Pitch: 91}, code: ActionErrorInvalidArgument},
		{name: "非整数方块坐标", in: ActionRequest{Kind: ActionDig, X: 0.5, Face: 1}, code: ActionErrorInvalidArgument},
		{name: "非法方块面", in: ActionRequest{Kind: ActionPlace, Face: 6}, code: ActionErrorInvalidArgument},
		{name: "越界快捷栏", in: ActionRequest{Kind: ActionSwitchItem, Slot: 9}, code: ActionErrorInvalidArgument},
		{name: "无效实体目标", in: ActionRequest{Kind: ActionInteractEntity, EntityID: 0}, code: ActionErrorInvalidArgument},
		{name: "无效窗口槽位", in: ActionRequest{Kind: ActionClickSlot, Slot: -1000}, code: ActionErrorInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.Validate()
			if err == nil {
				t.Fatal("参数应被拒绝")
			}
			coded, ok := err.(interface{ ErrorCode() string })
			if !ok || coded.ErrorCode() != tc.code {
				t.Fatalf("错误码=%v, 期望=%s", err, tc.code)
			}
		})
	}
}

func TestActionRequestValidCases(t *testing.T) {
	for _, request := range []ActionRequest{
		{Kind: ActionMove, X: 1, Y: 64, Z: -2},
		{Kind: ActionMoveTo, X: 1, Y: 64, Z: -2, Radius: .6},
		{Kind: ActionLookMove, X: 1, Y: 64, Z: -2, Yaw: 90, Pitch: -15},
		{Kind: ActionUseItem, Hand: 1},
		{Kind: ActionAttack, EntityID: 7},
		{Kind: ActionDig, X: 1, Y: 64, Z: -2, Face: 1},
		{Kind: ActionUseItemOnBlock, X: 1, Y: 64, Z: -2, Face: 1, CursorX: .5, CursorY: .5, CursorZ: .5},
		{Kind: ActionSwitchItem, Slot: 8},
		{Kind: ActionInteractEntity, EntityID: 7},
		{Kind: ActionRespawn},
	} {
		if err := request.Validate(); err != nil {
			t.Fatalf("%s 参数被错误拒绝: %v", request.Kind, err)
		}
	}
}

func TestExecuteActionRejectsBeforeWriting(t *testing.T) {
	b, frames, cleanup := newWireBot(t, 763)
	defer cleanup()
	err := b.ExecuteAction(context.Background(), ActionRequest{Kind: ActionDig, X: 0.25, Y: 64, Z: 0, Face: 1})
	if err == nil || structuredActionCode(err) != ActionErrorInvalidArgument {
		t.Fatalf("非法动作错误=%v", err)
	}
	select {
	case frame := <-frames:
		t.Fatalf("参数拒绝前不应写入服务端帧: %x", frame)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestExecuteActionNotConnected(t *testing.T) {
	err := (&Bot{}).ExecuteAction(context.Background(), ActionRequest{Kind: ActionMove, X: 1, Y: 64, Z: 1})
	if err == nil || structuredActionCode(err) != ActionErrorNotConnected {
		t.Fatalf("未连接错误=%v", err)
	}
}

func structuredActionCode(err error) string {
	if coded, ok := err.(interface{ ErrorCode() string }); ok {
		return coded.ErrorCode()
	}
	return ""
}
