package memory

import (
	"fmt"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

var (
	// LegacySessionEscape 保留旧会话键的百分号和井号编码规则。
	LegacySessionEscape = strings.NewReplacer("%", "%25", "#", "%23")
	// LegacySessionUnescape 还原旧会话键的百分号和井号编码。
	LegacySessionUnescape = strings.NewReplacer("%25", "%", "%23", "#")
)

// sessionKey 将当前 SID 转回已发布的会话存储键，保留平台兼容编码。
func sessionKey(c interface {
	Session() string
	Adapter() (*sdk.AdapterClient, error)
}) (string, error) {
	adapter, err := c.Adapter()
	if err != nil {
		return "", fmt.Errorf("read storage key adapter: %w", err)
	}
	sid := c.Session()
	instance, chatType, chat, thread, err := message.ParseSID(sid)
	if err != nil {
		return "", fmt.Errorf("read storage key session: %w", err)
	}

	platform := adapter.AdapterID()
	_, typedChat, _ := strings.Cut(sid, ":")
	typeName, _, _ := strings.Cut(typedChat, ":")
	switch {
	case platform == TelegramPlatform:
	case platform == QQPlatform && chatType == message.ChatPrivate:
		if !strings.HasPrefix(chat, QQDirectScene+":") {
			chat = QQPrivateScene + ":" + chat
		}
	default:
		chat = typeName + ":" + chat
	}

	key := platform + ":" + LegacySessionEscape.Replace(chat)
	if thread != "" {
		key += "#" + LegacySessionEscape.Replace(thread)
	}
	return key + "@" + instance, nil
}

const (
	// TelegramPlatform 保留 Telegram 平台标识。
	TelegramPlatform = "telegram"
	// QQPlatform 保留 QQ 平台标识。
	QQPlatform = "qq"
	// QQPrivateScene 保留 QQ 私聊的旧地址场景。
	QQPrivateScene = "c2c"
	// QQDirectScene 保留 QQ 频道私信的旧地址场景。
	QQDirectScene = "dm"
)
