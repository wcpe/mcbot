package bot

import "github.com/wcpe/mcbot/metrics"

// MetricsRecorder 保留 bot 包兼容别名；新代码请直接使用 metrics.Recorder。
type MetricsRecorder = metrics.Recorder

// MetricEvent 保留 bot 包兼容别名；新代码请直接使用 metrics.Event。
type MetricEvent = metrics.Event

// NewMetricsRecorder 保留 bot 包兼容入口；新代码请直接使用 metrics.NewRecorder。
func NewMetricsRecorder(path string) (*MetricsRecorder, error) {
	return metrics.NewRecorder(path)
}
