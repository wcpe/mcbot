package bot

import "github.com/wcpe/mcbot/entity"

// Entity 保留 bot 包兼容别名；新代码请直接使用 entity.Entity。
type Entity = entity.Entity

// EntityTracker 保留 bot 包兼容别名；新代码请直接使用 entity.Tracker。
type EntityTracker = entity.Tracker

// NewEntityTracker 保留 bot 包兼容入口；新代码请直接使用 entity.NewTracker。
func NewEntityTracker() *EntityTracker {
	return entity.NewTracker()
}

// NewEntityTrackerForVersion 保留 bot 包兼容入口；新代码请直接使用 entity.NewTrackerForVersion。
func NewEntityTrackerForVersion(protocol int32) *EntityTracker {
	return entity.NewTrackerForVersion(protocol)
}

func isEntityPacket(name string) bool {
	return entity.IsEntityPacket(name)
}

// stripPacketID 去掉帧首 varint 包 id，返回包体。
func stripPacketID(frame []byte) []byte {
	for i := 0; i < len(frame) && i < 5; i++ {
		if frame[i]&0x80 == 0 {
			return frame[i+1:]
		}
	}
	return nil
}
