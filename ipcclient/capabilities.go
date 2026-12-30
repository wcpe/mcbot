package ipcclient

// CapabilityAction 对应一个已注册的普通 IPC 动作。Available 只表示当前可发起请求，
// 具体参数、目标和服务端业务结果仍需独立检查。
type CapabilityAction struct {
	Name               string `json:"name"`
	RequiresConnection bool   `json:"requires_connection"`
	SupportsAsync      bool   `json:"supports_async"`
	ProtocolSupported  bool   `json:"protocol_supported"`
	Available          bool   `json:"available"`
	UnavailableReason  string `json:"unavailable_reason,omitempty"`
}

// Capabilities 是离线或连接级能力查询的稳定结果。
//
// 离线时只检查协议支持。连接级查询还会核对指定 Bot 的当前状态。
// CLIModProfiles 和 WorkerFeatures 分别描述直连 CLI 和专用 Worker 的能力。
type Capabilities struct {
	Scope                  string             `json:"scope"`
	Transport              string             `json:"transport"`
	ApplicationVersion     string             `json:"application_version"`
	IPCVersion             int                `json:"ipc_version"`
	GameProtocol           int32              `json:"game_protocol,omitempty"`
	GameVersion            string             `json:"game_version,omitempty"`
	SupportedGameProtocols []int32            `json:"supported_game_protocols"`
	ProtocolSupported      bool               `json:"protocol_supported"`
	ConnectionState        string             `json:"connection_state"`
	SessionReady           bool               `json:"session_ready"`
	CLIModProfiles         []string           `json:"cli_mod_profiles"`
	IPCSpawnProfiles       []string           `json:"ipc_spawn_profiles"`
	WorkerFeatures         []string           `json:"worker_features"`
	Actions                []CapabilityAction `json:"actions"`
	Events                 []string           `json:"events"`
	// EventStream 给出普通 IPC 的可订阅类别和输出预算。旧版进程不返回该字段。
	EventStream *EventStream `json:"event_stream,omitempty"`
	// MessageHistory 只报告消息窗口与容量，不返回历史正文。
	MessageHistory *MessageHistory `json:"message_history,omitempty"`
}

// MessageHistory 是查询时的连接消息窗口。离线查询仅提供上限。
type MessageHistory struct {
	Cursor            uint64 `json:"cursor"`
	OldestCursor      uint64 `json:"oldest_cursor"`
	Retained          int    `json:"retained"`
	Waiters           int    `json:"waiters"`
	MaxMessages       int    `json:"max_messages"`
	MaxBytes          int    `json:"max_bytes"`
	MaxWaiters        int    `json:"max_waiters"`
	MaxTextBytes      int    `json:"max_text_bytes"`
	MaxComponentBytes int    `json:"max_component_bytes"`
}
