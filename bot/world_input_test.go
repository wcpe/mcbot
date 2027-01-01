package bot

import (
	"fmt"
	"slices"
	"testing"

	"github.com/wcpe/mcproto/schema"
	"github.com/wcpe/mcproto/session"
)

// 代理切换后端时可能重发登录包或重生包。相同的前进输入需要分别送达两个后端。
func TestFirstInputAfterWorldSwitch(t *testing.T) {
	for _, protocol := range []int32{768, 769} {
		for _, packet := range []string{"login", "respawn"} {
			t.Run(fmt.Sprintf("%d/%s", protocol, packet), func(t *testing.T) {
				checkWorldInput(t, protocol, packet)
			})
		}
	}
}

func checkWorldInput(t *testing.T, protocol int32, packet string) {
	b, server, reg, frames := newMotionLoadedTestBot(t, protocol, newFlatGroundWorld())
	b.spawnCh, b.announceOnce = make(chan struct{}), make(chan struct{})
	inputID, ok := reg.PacketID("play", "toServer", "player_input")
	if !ok {
		t.Fatal("缺少输入包定义")
	}
	checkTick := func(want ...byte) {
		t.Helper()
		var got []byte
		for _, f := range captureMotionStep(t, b, server, reg, frames) {
			if f.id != inputID {
				continue
			}
			if len(f.body) != 1 {
				t.Fatalf("输入包长度为 %d", len(f.body))
			}
			got = append(got, f.body[0])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("对端收到的输入为 %v，期望 %v", got, want)
		}
	}
	position := func(id int32) {
		t.Helper()
		spawn := session.PlayerPose{X: 8.5, Y: 64, Z: 8.5}
		if err := b.applyCorrection(session.PositionCorrection{ID: id, PlayerPose: spawn}); err != nil {
			t.Fatal(err)
		}
	}

	position(1)
	b.WalkToward(13, 8.5, 0, false)
	checkTick(1)
	position(2) // 同一世界内的位置校正应保留按键去重状态。
	b.WalkToward(13, 8.5, 0, false)
	checkTick()

	const world = "minecraft:overworld"
	ty, ok := reg.LookupDir("play", "toClient", "packet_"+packet)
	if !ok {
		t.Fatalf("缺少 %s 包定义", packet)
	}
	body, err := schema.Encode(reg, ty, map[string]any{
		"entityId": int32(1), "isHardcore": false, "worldNames": []any{world},
		"maxPlayers": 20, "viewDistance": 8, "simulationDistance": 8,
		"reducedDebugInfo": false, "enableRespawnScreen": true, "doLimitedCrafting": false,
		"worldState": map[string]any{
			"dimension": 0, "name": world, "hashedSeed": int64(0), "gamemode": "survival",
			"previousGamemode": uint8(255), "isDebug": false, "isFlat": true,
			"death": nil, "portalCooldown": 0, "seaLevel": 63,
		},
		"enforcesSecureChat": false, "copyMetadata": uint8(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	b.observeState(packet, body)
	if s := b.State(); s.Ready || s.Dimension != world {
		t.Fatal("没有进入等待新世界定位的状态")
	}
	b.World = newFlatGroundWorld()
	position(3)
	b.WalkToward(13, 8.5, 0, false)
	checkTick(1)
	b.WalkToward(13, 8.5, 0, false)
	checkTick()
	b.StopMoving()
	checkTick(0)
	checkTick()
}
