package messaging

import (
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// Target 保存任务的完整 SID、文本限额快照及旧版本地址字段。
type Target struct {
	SID       string           `json:"sid"`
	TextLimit uint64           `json:"text_limit"` // 创建时的文本上限快照；0 表示无已知上限。
	TextUnit  message.TextUnit `json:"text_unit"`  // TextLimit 的计量单位。

	LegacyInstance string `json:"instance,omitempty"`
	LegacyChat     string `json:"chat,omitempty"`
	LegacyThread   string `json:"thread,omitempty"`
}

// ReadSID 优先校验完整 SID，缺失时解析旧任务地址。
// 第二个返回值为 true 时，投递前须查询旧 Telegram 地址对应的群组或频道类型。
func (t Target) ReadSID() (string, bool, error) {
	if t.SID != "" {
		_, _, _, _, err := message.ParseSID(t.SID)
		return t.SID, false, err
	}
	return legacyTaskSID(t.LegacyInstance, t.LegacyChat, t.LegacyThread)
}

// MatchesSession 比较任务与可信当前会话，兼容尚待确认类型的 Telegram 地址。
func (t Target) MatchesSession(current string) bool {
	sid, needsChatType, err := t.ReadSID()
	if err != nil {
		return false
	}
	if needsChatType {
		instance, _, chat, thread, err := message.ParseSID(current)
		return err == nil && sid == message.SID(instance, message.ChatUnspecified, chat, thread)
	}
	return sid == current
}
