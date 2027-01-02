package bot

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/wcpe/mcproto/profile"
	"github.com/wcpe/mcproto/version"
)

// 动作名称是各入口之间共享的稳定语义标识。
const (
	ActionMove           = "move"
	ActionMoveTo         = "move_to"
	ActionLookMove       = "look_move"
	ActionLook           = "look"
	ActionUseItem        = "use_item"
	ActionUseItemOnBlock = "use_item_on_block"
	ActionAttack         = "attack"
	ActionDig            = "dig"
	ActionPlace          = "place"
	ActionInteract       = "interact"
	ActionSwitchItem     = "switch_item"
	ActionInteractEntity = "interact_entity"
	ActionInteractAt     = "interact_at"
	ActionRespawn        = "respawn"
	ActionCloseWindow    = "close_window"
	ActionClickSlot      = "click_slot"
)

// 动作错误码在普通 IPC、Worker 事件和场景结果中保持一致。
const (
	ActionErrorUnsupported     = "ACTION_UNSUPPORTED"
	ActionErrorInvalidArgument = "ACTION_INVALID_ARGUMENT"
	ActionErrorNotConnected    = "ACTION_NOT_CONNECTED"
	ActionErrorExecutionFailed = "ACTION_EXECUTION_FAILED"
)

// ActionError 是跨入口传递的动作错误。
type ActionError struct {
	Code    string
	Message string
	Cause   error
}

func (e *ActionError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *ActionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ErrorCode 让编排层复用稳定的动作错误分类。
func (e *ActionError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func actionInvalid(format string, args ...any) error {
	return &ActionError{Code: ActionErrorInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

func actionUnsupported(name string) error {
	return &ActionError{Code: ActionErrorUnsupported, Message: fmt.Sprintf("不支持的动作 %q", name)}
}

func actionExecution(err error) error {
	if err == nil {
		return nil
	}
	var actionErr *ActionError
	if errors.As(err, &actionErr) {
		return err
	}
	if errors.Is(err, profile.ErrUnsupported) {
		return &ActionError{Code: ActionErrorUnsupported, Message: err.Error(), Cause: err}
	}
	return &ActionError{Code: ActionErrorExecutionFailed, Message: err.Error(), Cause: err}
}

// ActionReadiness 描述连接是否处于 play 阶段，以及物理循环当前能否接收移动意图。
type ActionReadiness struct {
	Play    bool
	CanWalk bool
	CanJump bool
}

// ActionReadiness 读取当前连接的动作条件。重生后需要等待新的权威位置，
// 仅检查首次出生的通知会把这段等待期误判为可以行走。
func (b *Bot) ActionReadiness() ActionReadiness {
	if b == nil || b.closed == nil {
		return ActionReadiness{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.configuring.Load() {
		return ActionReadiness{}
	}
	select {
	case <-b.closed:
		return ActionReadiness{}
	default:
	}
	return ActionReadiness{
		Play:    true,
		CanWalk: b.canWalkLocked() && (!b.healthKnown || b.health > 0),
		CanJump: b.motionReady && b.canJumpLocked(),
	}
}

// ActionRequest 是 CLI、普通 IPC、Worker 和 bot_op 共用的动作参数。
// 坐标字段使用 float64 以兼容现有 IPC。方块动作会额外要求坐标为整数。
type ActionRequest struct {
	Kind        string  `json:"action"`
	X           float64 `json:"x,omitempty"`
	Y           float64 `json:"y,omitempty"`
	Z           float64 `json:"z,omitempty"`
	Yaw         float32 `json:"yaw,omitempty"`
	Pitch       float32 `json:"pitch,omitempty"`
	Hand        int32   `json:"hand,omitempty"`
	EntityID    int32   `json:"entityId,omitempty"`
	Face        int32   `json:"face,omitempty"`
	Slot        int16   `json:"slot,omitempty"`
	WindowID    uint8   `json:"windowId,omitempty"`
	Button      int8    `json:"button,omitempty"`
	Radius      float64 `json:"radius,omitempty"`
	DurationMS  int64   `json:"durationMs,omitempty"`
	Nearest     bool    `json:"nearest,omitempty"`
	Hostile     bool    `json:"hostile,omitempty"`
	Engage      bool    `json:"engage,omitempty"`
	Sprint      bool    `json:"sprint,omitempty"`
	CursorX     float32 `json:"cursorX,omitempty"`
	CursorY     float32 `json:"cursorY,omitempty"`
	CursorZ     float32 `json:"cursorZ,omitempty"`
	InsideBlock bool    `json:"insideBlock,omitempty"`
}

// Validate 检查动作参数，不触碰连接和服务端。
func (r ActionRequest) Validate() error {
	if r.Kind == "" {
		return actionInvalid("动作名称不能为空")
	}
	if r.Hand < 0 || r.Hand > 1 {
		return actionInvalid("手应为 0 或 1")
	}
	if r.DurationMS < 0 || r.DurationMS > 86400000 {
		return actionInvalid("动作时长无效")
	}
	if !finiteAngle(r.Yaw) || !finiteAngle(r.Pitch) || r.Pitch < -90 || r.Pitch > 90 {
		return actionInvalid("视角无效")
	}
	switch r.Kind {
	case ActionMove, ActionLookMove:
		if err := validatePosition(r.X, r.Y, r.Z); err != nil {
			return err
		}
	case ActionMoveTo:
		if err := validatePosition(r.X, r.Y, r.Z); err != nil {
			return err
		}
		if math.IsNaN(r.Radius) || math.IsInf(r.Radius, 0) || r.Radius < 0 {
			return actionInvalid("移动半径无效")
		}
	case ActionLook:
	case ActionUseItem:
	case ActionAttack:
		if !r.Nearest && r.EntityID <= 0 {
			return actionInvalid("实体目标必须为正数")
		}
	case ActionDig, ActionPlace, ActionInteract, ActionUseItemOnBlock:
		if err := validateBlockPosition(r.X, r.Y, r.Z); err != nil {
			return err
		}
		if r.Face < 0 || r.Face > 5 {
			return actionInvalid("方块面应为 0..5")
		}
		if r.Kind == ActionUseItemOnBlock &&
			(!finiteAngle(r.CursorX) || !finiteAngle(r.CursorY) || !finiteAngle(r.CursorZ) ||
				r.CursorX < 0 || r.CursorX > 1 || r.CursorY < 0 || r.CursorY > 1 || r.CursorZ < 0 || r.CursorZ > 1) {
			return actionInvalid("方块命中点应在 0..1")
		}
	case ActionSwitchItem:
		if r.Slot < 0 || r.Slot > 8 {
			return actionInvalid("快捷栏槽位应为 0..8")
		}
	case ActionInteractEntity:
		if r.EntityID <= 0 {
			return actionInvalid("实体目标必须为正数")
		}
	case ActionInteractAt:
		if r.EntityID <= 0 {
			return actionInvalid("实体目标必须为正数")
		}
		if !finiteFloat(float64(r.X)) || !finiteFloat(float64(r.Y)) || !finiteFloat(float64(r.Z)) {
			return actionInvalid("实体命中点无效")
		}
	case ActionRespawn, ActionCloseWindow:
	case ActionClickSlot:
		if r.Slot < -999 {
			return actionInvalid("窗口槽位无效")
		}
		if r.Button < 0 || r.Button > 1 {
			return actionInvalid("窗口按钮应为 0 或 1")
		}
	default:
		return actionUnsupported(r.Kind)
	}
	return nil
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finiteAngle(value float32) bool {
	return finiteFloat(float64(value))
}

func validatePosition(x, y, z float64) error {
	if !finiteFloat(x) || !finiteFloat(y) || !finiteFloat(z) || math.Abs(x) > 3e7 || math.Abs(z) > 3e7 || math.Abs(y) > 2e7 {
		return actionInvalid("坐标超出范围")
	}
	return nil
}

func validateBlockPosition(x, y, z float64) error {
	if err := validatePosition(x, y, z); err != nil {
		return err
	}
	if math.Trunc(x) != x || math.Trunc(y) != y || math.Trunc(z) != z {
		return actionInvalid("方块坐标必须为整数")
	}
	return nil
}

func blockCoordinate(value float64) int32 { return int32(value) }

// CheckProtocol 在参数校验后检查动作的手位与交互点布局，不检查连接状态或服务端权限。
func (r ActionRequest) CheckProtocol(protocol int32) error {
	if !version.Supported(protocol) {
		return actionUnsupported(r.Kind)
	}
	features := profile.For(protocol)
	takesHand := r.Kind == ActionUseItem || r.Kind == ActionUseItemOnBlock || r.Kind == ActionInteractEntity || r.Kind == ActionInteractAt
	if (takesHand && r.Hand == 1 && !features.Offhand) || (r.Kind == ActionInteractAt && features.Stance) {
		return actionUnsupported(r.Kind)
	}

	return nil
}

// ExecuteAction 执行共用动作。保留 Bot 原有方法，入口层通过此方法统一校验和错误映射。
func (b *Bot) ExecuteAction(ctx context.Context, r ActionRequest) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if b == nil || b.conn == nil {
		return &ActionError{Code: ActionErrorNotConnected, Message: "Bot 尚未连接"}
	}
	if b.closed != nil {
		select {
		case <-b.closed:
			return &ActionError{Code: ActionErrorNotConnected, Message: "Bot 连接已关闭"}
		default:
		}
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return &ActionError{Code: ActionErrorExecutionFailed, Message: ctx.Err().Error(), Cause: ctx.Err()}
		default:
		}
	}
	if err := r.CheckProtocol(b.Protocol); err != nil {
		return err
	}
	if r.Kind == ActionAttack && !r.Nearest && b.Entities != nil {
		entity, ok := b.Entities.Get(r.EntityID)
		if !ok || !entity.Attackable(b.OwnEntityID()) {
			return actionInvalid("实体 %d 不可攻击或已离开视野", r.EntityID)
		}
	}
	if (r.Kind == ActionInteractEntity || r.Kind == ActionInteractAt) && b.Entities != nil {
		entity, ok := b.Entities.Get(r.EntityID)
		if !ok || entity.Dead || entity.Spectator {
			return actionInvalid("实体 %d 不可交互或已离开视野", r.EntityID)
		}
	}

	var err error
	switch r.Kind {
	case ActionMove:
		err = b.SendPosition(r.X, r.Y, r.Z)
	case ActionMoveTo:
		b.WalkToward(r.X, r.Z, r.Radius, r.Sprint)
	case ActionLookMove:
		err = b.SendPositionLook(r.X, r.Y, r.Z, r.Yaw, r.Pitch)
	case ActionLook:
		err = b.Look(r.Yaw, r.Pitch)
	case ActionUseItem:
		err = b.UseHand(r.Hand)
	case ActionUseItemOnBlock:
		err = b.UseItemOnBlock(r.Hand, blockCoordinate(r.X), blockCoordinate(r.Y), blockCoordinate(r.Z), r.Face, r.CursorX, r.CursorY, r.CursorZ, r.InsideBlock)
	case ActionAttack:
		if r.Nearest {
			var ok bool
			if r.Hostile {
				_, ok = b.AttackNearestNonPlayer()
			} else {
				_, ok = b.AttackNearest()
			}
			if !ok {
				return &ActionError{Code: ActionErrorExecutionFailed, Message: "未找到可攻击目标"}
			}
			return nil
		}
		if r.Engage && !b.Engage(r.EntityID, false) {
			return &ActionError{Code: ActionErrorExecutionFailed, Message: "目标不可攻击、冷却中或超出射程"}
		}
		if !r.Engage {
			err = b.Attack(r.EntityID)
		}
	case ActionDig:
		duration := time.Duration(r.DurationMS) * time.Millisecond
		if ctx == nil {
			ctx = context.Background()
		}
		err = b.DigContext(ctx, blockCoordinate(r.X), blockCoordinate(r.Y), blockCoordinate(r.Z), int8(r.Face), duration)
	case ActionPlace:
		err = b.PlaceBlock(blockCoordinate(r.X), blockCoordinate(r.Y), blockCoordinate(r.Z), r.Face)
	case ActionInteract:
		err = b.OpenBlock(blockCoordinate(r.X), blockCoordinate(r.Y), blockCoordinate(r.Z), r.Face)
	case ActionSwitchItem:
		err = b.SetHeldItem(r.Slot)
	case ActionInteractEntity:
		err = b.conn.Interact(r.EntityID, r.Hand, false)
	case ActionInteractAt:
		err = b.InteractAt(r.EntityID, float32(r.X), float32(r.Y), float32(r.Z), r.Hand)
	case ActionRespawn:
		err = b.Respawn()
	case ActionCloseWindow:
		err = b.CloseContainer(r.WindowID)
	case ActionClickSlot:
		err = b.ClickWindowSlot(r.WindowID, r.Slot, r.Button)
	default:
		return actionUnsupported(r.Kind)
	}
	return actionExecution(err)
}
