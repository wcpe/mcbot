package ipcclient

import "encoding/json"

// ProtocolVersion 是普通 stdin/stdout JSON IPC 的当前版本。
const ProtocolVersion = 1

// ProtocolVersionName 是面向版本查询和文档的稳定版本名称。
const ProtocolVersionName = "v1"

// TransportName 是普通 IPC 的传输名称。
const TransportName = "stdio-json"

// IPCActionEvent 是异步动作生命周期事件的名称。
const IPCActionEvent = "action"

const (
	// IPCActionStatusAccepted 表示请求已经进入当前 Bot 代次的等待队列。
	IPCActionStatusAccepted = "accepted"
	// IPCActionStatusCompleted 表示 mcbot 已完成本地动作执行。
	IPCActionStatusCompleted = "completed"
	// IPCActionStatusFailed 表示动作执行失败。
	IPCActionStatusFailed = "failed"
	// IPCActionStatusCancelled 表示动作在完成前被取消或连接断开。
	IPCActionStatusCancelled = "cancelled"
	// IPCActionStatusTimeout 表示动作达到 IPC 截止时间。
	IPCActionStatusTimeout = "timeout"
)

// Command 是普通 IPC 的命令结构。
//
// Protocol、ID 等字段保留现有客户端使用的名称。新客户端应先使用
// negotiate 协商，再用 GameProtocol 和 RequestID 等带作用域的字段。
type Command struct {
	Cmd             string   `json:"cmd"`
	ID              string   `json:"id,omitempty"`
	RequestID       string   `json:"request_id,omitempty"`
	IPCVersions     []int    `json:"ipc_versions,omitempty"`
	IPCVersion      int      `json:"ipc_version,omitempty"`
	RequiredActions []string `json:"required_actions,omitempty"`
	// LifecycleEvents 在协商 v1 后通过 spawn 显式开启本次连接的登录与出生事件。
	LifecycleEvents bool `json:"lifecycle_events,omitempty"`
	// SubscriptionID 在单个 Bot 的连接代次内标识一份订阅，和命令的 RequestID 相互独立。
	SubscriptionID string `json:"subscription_id,omitempty"`
	Category       string `json:"category,omitempty"`
	// Generation 非零时，订阅操作只允许作用于指定连接。
	Generation      uint64          `json:"generation,omitempty"`
	Addr            string          `json:"addr,omitempty"`
	Protocol        int32           `json:"protocol,omitempty"`
	GameProtocol    int32           `json:"game_protocol,omitempty"`
	Username        string          `json:"username,omitempty"`
	Message         string          `json:"message,omitempty"`
	Text            string          `json:"text,omitempty"`
	X               float64         `json:"x,omitempty"`
	Y               float64         `json:"y,omitempty"`
	Z               float64         `json:"z,omitempty"`
	Radius          float64         `json:"radius,omitempty"`
	Yaw             float32         `json:"yaw,omitempty"`
	Pitch           float32         `json:"pitch,omitempty"`
	Hand            int32           `json:"hand,omitempty"`
	Entity          int32           `json:"entity,omitempty"`
	Face            int8            `json:"face,omitempty"`
	Slot            int16           `json:"slot,omitempty"`
	Role            string          `json:"role,omitempty"`
	MoveHz          int             `json:"move_hz,omitempty"`
	Config          json.RawMessage `json:"config,omitempty"`
	Target          string          `json:"target,omitempty"`
	DurationMS      int64           `json:"duration_ms,omitempty"`
	TimeoutMS       int64           `json:"timeout_ms,omitempty"`
	TargetRequestID string          `json:"target_request_id,omitempty"`
}

// EffectiveGameProtocol 返回新字段或旧字段中的游戏协议号。
func (c Command) EffectiveGameProtocol() int32 {
	if c.GameProtocol != 0 {
		return c.GameProtocol
	}
	return c.Protocol
}

// XI 返回需要整型方块坐标的 X 分量。
func (c Command) XI() int32 { return int32(c.X) }

// YI 返回需要整型方块坐标的 Y 分量。
func (c Command) YI() int32 { return int32(c.Y) }

// ZI 返回需要整型方块坐标的 Z 分量。
func (c Command) ZI() int32 { return int32(c.Z) }

// Event 是普通 IPC 的事件结构。
type Event struct {
	Event     string `json:"event"`
	ID        string `json:"id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
	// Retryable 仅提示条件改变后可重新尝试，不保证重放已有副作用的命令安全。
	Retryable bool `json:"retryable,omitempty"`
	// Fatal 表示控制进程不能继续工作。缺省时错误只影响当前命令或 Bot。
	Fatal                bool          `json:"fatal,omitempty"`
	Reason               string        `json:"reason,omitempty"`
	Transport            string        `json:"transport,omitempty"`
	ApplicationVersion   string        `json:"application_version,omitempty"`
	IPCVersion           int           `json:"ipc_version,omitempty"`
	SupportedIPCVersions []int         `json:"supported_ipc_versions,omitempty"`
	GameProtocol         int32         `json:"game_protocol,omitempty"`
	Action               string        `json:"action,omitempty"`
	Status               string        `json:"status,omitempty"`
	Terminal             bool          `json:"terminal,omitempty"`
	Generation           uint64        `json:"generation,omitempty"`
	TargetRequestID      string        `json:"target_request_id,omitempty"`
	Capabilities         *Capabilities `json:"capabilities,omitempty"`
	SubscriptionID       string        `json:"subscription_id,omitempty"`
	Category             string        `json:"category,omitempty"`
	// Coalesced 是本订阅自创建以来被更新值替换的累计样本数。
	Coalesced uint64              `json:"coalesced,omitempty"`
	Block     *BlockChange        `json:"block,omitempty"`
	Position  *PositionCorrection `json:"position,omitempty"`
	// Queue 仅在协商后的 exiting 上汇总本进程的队列统计。
	Queue *QueueStats `json:"queue,omitempty"`
	// RequiredActionIndex 从零计数，预检失败时即使动作名不受信任也能定位原始请求。
	RequiredActionIndex *int `json:"required_action_index,omitempty"`
	// Sequence 在启用生命周期事件的每个连接代次内从 1 递增。
	Sequence uint64 `json:"sequence,omitempty"`
	// SpawnRound 是服务端权威出生位置的轮次。首次进入世界为 1，重生后递增。
	SpawnRound uint64 `json:"spawn_round,omitempty"`
}

// SendCommand 使用类型化命令发送一行 JSON。
func (c *Client) SendCommand(command Command) error {
	data, err := json.Marshal(command)
	if err != nil {
		return err
	}
	return c.sendLine(data)
}
