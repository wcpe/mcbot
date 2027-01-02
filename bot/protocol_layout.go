package bot

// 仅保留当前协议库的公开特征中未单独描述的客户端差异。
// 这些判断不用于接纳未知协议，连接准入仍通过版本注册表。
func namespacedChannels(protocol int32) bool { return protocol >= 393 }
func sneakEntityAction(protocol int32) bool  { return protocol <= 770 }
func explosionRemovesBlocks(protocol int32) bool {
	switch protocol {
	case 763, 764:
		return true
	default:
		return false
	}
}

func resourcePackUUID(protocol int32) bool { return protocol >= 765 }
