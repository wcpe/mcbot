package ipcclient

// ReconnectPolicy 只约束一次断线后的恢复，不循环续期，也不会重放已提交的动作。
type ReconnectPolicy struct {
	DelayMS     int64 `json:"delay_ms"`
	MaxAttempts int   `json:"max_attempts"`
}
