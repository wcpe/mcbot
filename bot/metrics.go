package bot

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// MetricsRecorder bot 事件指标 jsonl 记录器。
// 设计目标：压测复盘可机读——每行一个事件 json，离线用 jq/python 聚合，
// 不引入任何 metrics 库依赖（压测工具链外零成本）。
type MetricsRecorder struct {
	mu  sync.Mutex
	f   *os.File
	enc *json.Encoder
}

// MetricEvent 一条指标事件。
type MetricEvent struct {
	Time  time.Time `json:"time"`
	Bot   string    `json:"bot"`
	Kind  string    `json:"kind"` // login_ok/login_fail/disconnect/action_error/online_probe
	Detail string   `json:"detail,omitempty"`
}

// NewMetricsRecorder 打开 jsonl 记录文件（追加模式）。
func NewMetricsRecorder(path string) (*MetricsRecorder, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开指标文件失败: %w", err)
	}
	return &MetricsRecorder{f: f, enc: json.NewEncoder(f)}, nil
}

// Record 写一条事件。并发安全。
func (m *MetricsRecorder) Record(botName, kind, detail string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.enc.Encode(MetricEvent{Time: time.Now().UTC(), Bot: botName, Kind: kind, Detail: detail})
}

// Close 关闭记录器。
func (m *MetricsRecorder) Close() error {
	if m == nil {
		return nil
	}
	return m.f.Close()
}
