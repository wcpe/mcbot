package bot

import (
	"encoding/json"
	"strings"

	"github.com/wcpe/mcproto/profile"
)

// 消息只提取字面文本及 extra。翻译键、点击事件、悬停文本等不能充当场景响应。
func (b *Bot) observeSystemMessage(body []byte) {
	if len(body) > 16<<10 {
		return
	}
	fields, ok, err := b.conn.DecodeClientbound("system_chat", body)
	if err != nil || !ok {
		return
	}
	overlay, ok := fields["isActionBar"].(bool)
	if !ok || overlay {
		return
	}
	content := fields["content"]
	if !profile.For(b.Protocol).NBTChat {
		raw, ok := content.(string)
		if !ok || json.Unmarshal([]byte(raw), &content) != nil {
			return
		}
	}
	var text strings.Builder
	if appendMessageText(&text, content, 0) && text.Len() > 0 {
		b.OnSystemMessage(text.String())
	}
}

func appendMessageText(out *strings.Builder, component any, depth int) bool {
	if depth > 12 {
		return false
	}
	switch c := component.(type) {
	case string:
		out.WriteString(c)
	case []any:
		for _, child := range c {
			if !appendMessageText(out, child, depth+1) {
				return false
			}
		}
	case map[string]any:
		text, ok := c["text"].(string)
		if !ok {
			return false
		}
		out.WriteString(text)
		if extra, ok := c["extra"]; ok {
			return appendMessageText(out, extra, depth+1)
		}
	default:
		return false
	}
	return true
}
