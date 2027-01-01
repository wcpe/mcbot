package ipcclient

import "encoding/json"

const (
	// CategoryMessage 订阅按连接排序的聊天、系统消息和动作栏。
	CategoryMessage = "message"
	// CategoryPayload 订阅指定频道的二进制插件消息。
	CategoryPayload = "payload"
	// CategoryBlockChange 订阅服务端下发的单个方块状态变更。
	CategoryBlockChange = "block_change"
	// CategoryPositionCorrection 订阅已完成确认的服务端位置校正。
	CategoryPositionCorrection = "position_correction"
	// CategoryState 订阅服务端权威玩家状态变化。
	CategoryState = "state"
)

// EventStream 描述当前程序允许订阅的遥测及有界输出的容量。
type EventStream struct {
	Categories             []string `json:"categories"`
	MaxCommandBytes        int      `json:"max_command_bytes"`
	MaxEventBytes          int      `json:"max_event_bytes"`
	MaxControlFrames       int      `json:"max_control_frames"`
	MaxControlBytes        int      `json:"max_control_bytes"`
	MaxSubscriptions       int      `json:"max_subscriptions"`
	MaxSubscriptionsPerBot int      `json:"max_subscriptions_per_bot"`
	// MaxSubscriptionIDBytes 分别限制订阅索引中的 Bot ID 和订阅 ID。
	MaxSubscriptionIDBytes int `json:"max_subscription_id_bytes"`
	// 插件消息的大小按原始字节计，编码后还须满足整帧预算。
	PayloadEncoding         string `json:"payload_encoding,omitempty"`
	MaxChannelBytes         int    `json:"max_channel_bytes,omitempty"`
	MaxOutboundPayloadBytes int    `json:"max_outbound_payload_bytes,omitempty"`
	MaxInboundPayloadBytes  int    `json:"max_inbound_payload_bytes,omitempty"`
}

// QueueStats 统计写出退出事件前的峰值。仅可合并的订阅样本计入 Coalesced 和 Discarded。
type QueueStats struct {
	// DroppedMessages 统计输出拥塞期间未能交付的订阅消息份数。
	DroppedMessages uint64 `json:"dropped_messages,omitempty"`
	// DroppedPayloads 单独统计因输出拥塞而丢弃的插件消息份数。
	DroppedPayloads uint64 `json:"dropped_payloads,omitempty"`
	// DroppedInventory 统计输出拥塞期间未能交付的背包更新份数。
	DroppedInventory  uint64 `json:"dropped_inventory,omitempty"`
	PeakControlFrames int    `json:"peak_control_frames"`
	PeakControlBytes  int    `json:"peak_control_bytes"`
	PeakTelemetry     int    `json:"peak_telemetry"`
	Coalesced         uint64 `json:"coalesced"`
	Discarded         uint64 `json:"discarded"`
}

// Message 是单个连接收到的正文。Cursor 仅在该代次内有序，独立于生命周期序号。
type Message struct {
	Cursor           uint64          `json:"cursor"`
	ReceivedAtMS     int64           `json:"received_at_ms"`
	SpawnRound       uint64          `json:"spawn_round"`
	Kind             string          `json:"kind"`
	Packet           string          `json:"packet"`
	Text             string          `json:"text"`
	TextOmitted      bool            `json:"text_omitted,omitempty"`
	Literal          bool            `json:"literal"`
	Component        json.RawMessage `json:"component,omitempty"`
	ComponentOmitted bool            `json:"component_omitted,omitempty"`
}

// BlockChange 是服务端广播的绝对方块坐标及对应游戏版本的状态编号。
type BlockChange struct {
	X       int32 `json:"x"`
	Y       int32 `json:"y"`
	Z       int32 `json:"z"`
	StateID int64 `json:"state_id"`
}

// PositionCorrection 是已解析相对位的服务端校正，不包含本地运动推算。
type PositionCorrection struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
	Yaw   float32 `json:"yaw"`
	Pitch float32 `json:"pitch"`
}

// StateSnapshot 是一个连接代次和世界轮次内的权威玩家状态。
// 可选字段为 nil 时表示服务端尚未提供该字段，不能按零值解释。
type StateSnapshot struct {
	Status        string              `json:"status"`
	Ready         bool                `json:"ready"`
	Position      *PositionCorrection `json:"position,omitempty"`
	Health        *float32            `json:"health,omitempty"`
	Food          *int                `json:"food,omitempty"`
	Dimension     *string             `json:"dimension,omitempty"`
	OnGround      *bool               `json:"on_ground,omitempty"`
	StateSequence uint64              `json:"state_sequence"`
	WorldSequence uint64              `json:"world_sequence"`
	PoseSequence  uint64              `json:"pose_sequence"`
	BlockSequence uint64              `json:"block_sequence"`
	SpawnRound    uint64              `json:"spawn_round"`
}
