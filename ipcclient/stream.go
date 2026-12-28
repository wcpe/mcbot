package ipcclient

const (
	// CategoryBlockChange 订阅服务端下发的单个方块状态变更。
	CategoryBlockChange = "block_change"
	// CategoryPositionCorrection 订阅已完成确认的服务端位置校正。
	CategoryPositionCorrection = "position_correction"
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
}

// QueueStats 统计写出退出事件前的峰值。仅可合并的订阅样本计入 Coalesced 和 Discarded。
type QueueStats struct {
	PeakControlFrames int    `json:"peak_control_frames"`
	PeakControlBytes  int    `json:"peak_control_bytes"`
	PeakTelemetry     int    `json:"peak_telemetry"`
	Coalesced         uint64 `json:"coalesced"`
	Discarded         uint64 `json:"discarded"`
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
