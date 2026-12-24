package bot

import (
	"runtime"
	"testing"
)

// BenchmarkBotStateFootprintPerBot 记录默认 Bot 与启用可选状态模型后的每 bot 分配量。
// 批量构造再按 bot 归一化，降低单次分配测量的噪声，并为压测规模提供可复现基线。
func BenchmarkBotStateFootprintPerBot(b *testing.B) {
	for _, test := range []struct {
		name       string
		withStates bool
	}{
		{name: "bare", withStates: false},
		{name: "entity_inventory_world", withStates: true},
	} {
		b.Run(test.name, func(b *testing.B) {
			const botsPerBatch = 128
			b.ReportAllocs()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			b.ResetTimer()
			for iteration := 0; iteration < b.N; iteration++ {
				bots := make([]*Bot, botsPerBatch)
				for index := range bots {
					bot := &Bot{}
					if test.withStates {
						bot.Entities = NewEntityTrackerForVersion(763)
						bot.Inventory = NewInventoryTracker()
						bot.World = NewWorldStore()
					}
					bots[index] = bot
				}
				runtime.KeepAlive(bots)
			}
			b.StopTimer()
			runtime.ReadMemStats(&after)
			perBot := float64(b.N * botsPerBatch)
			b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/perBot, "B/bot")
			b.ReportMetric(float64(after.Mallocs-before.Mallocs)/perBot, "allocs/bot")
		})
	}
}
