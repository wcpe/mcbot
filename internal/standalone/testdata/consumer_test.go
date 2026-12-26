package consumer

import (
	"testing"

	"github.com/wcpe/mcbot/bot"
)

// TestPublicWorld 仅通过公开 API 验证负坐标的区块换算与卸载。
func TestPublicWorld(t *testing.T) {
	b := &bot.Bot{Protocol: 763, World: bot.NewWorldStore()}
	var heights [256]int16
	heights[2*16+15] = 68
	b.World.SetChunk(-1, 0, &heights)
	if y, ok := b.World.GroundY(-0.25, 2.5); !ok || y != 68 {
		t.Fatalf("负坐标地面高度错误：%v, %v", y, ok)
	}
	b.World.ForgetChunk(-1, 0)
	if _, ok := b.World.GroundY(-0.25, 2.5); ok {
		t.Fatal("区块卸载后仍可查询到地面")
	}
}
