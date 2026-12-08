package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/action"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

const (
	telegramPlatform = "telegram"
	telegramGetChat  = "telegram.get_chat"
	qqPlatform       = "qq"
	qqPrivateScene   = "c2c"
	qqDirectScene    = "dm"
)

var (
	legacySessionEscape   = strings.NewReplacer("%", "%25", "#", "%23")
	legacySessionUnescape = strings.NewReplacer("%25", "%", "%23", "#")
)

// sessionKey 从当前会话还原 Agent 的既有存储键；发消息和查询目标使用 SDK 的 SID。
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
	case platform == telegramPlatform:
	case platform == qqPlatform && chatType == message.ChatPrivate:
		if !strings.HasPrefix(chat, qqDirectScene+":") {
			chat = qqPrivateScene + ":" + chat
		}
	default:
		chat = typeName + ":" + chat
	}

	key := platform + ":" + legacySessionEscape.Replace(chat)
	if thread != "" {
		key += "#" + legacySessionEscape.Replace(thread)
	}
	return key + "@" + instance, nil
}

// legacyTaskSID 解码旧目标，标记需要确认类型的 Telegram 负数会话。
func legacyTaskSID(instance, previousChat, thread string) (sid string, needsChatType bool, err error) {
	platform, encoded, ok := strings.Cut(previousChat, ":")
	chat := legacySessionUnescape.Replace(encoded)
	if !ok || platform == "" || chat == "" || strings.ContainsRune(encoded, '#') || legacySessionEscape.Replace(chat) != encoded {
		return "", false, fmt.Errorf("invalid stored task chat %q", previousChat)
	}

	chatType := message.ChatUnspecified
	scene, id, hasScene := strings.Cut(chat, ":")
	switch {
	case platform == telegramPlatform:
		number, err := strconv.ParseInt(chat, 10, 64)
		if err != nil {
			return "", false, fmt.Errorf("decode stored Telegram chat %q: %w", chat, err)
		}
		if number == 0 {
			return "", false, fmt.Errorf("stored Telegram chat ID must be nonzero")
		}
		needsChatType = number < 0
		if number > 0 {
			chatType = message.ChatPrivate
		}
	case hasScene && id != "":
		switch {
		case platform == qqPlatform && scene == qqPrivateScene:
			chatType, chat = message.ChatPrivate, id
		case platform == qqPlatform && scene == qqDirectScene:
			chatType = message.ChatPrivate
		case scene == "private":
			chatType, chat = message.ChatPrivate, id
		case scene == "group":
			chatType, chat = message.ChatGroup, id
		case scene == "channel":
			chatType, chat = message.ChatChannel, id
		case scene == "other":
			chat = id
		}
	}
	sid = message.SID(instance, chatType, chat, thread)
	_, _, _, _, err = message.ParseSID(sid)
	return sid, needsChatType, err
}

// resolveTelegramTaskSID 按平台确认旧目标类型，只在群查询被拒绝时尝试频道查询。
func resolveTelegramTaskSID(ctx context.Context, sid string) (string, error) {
	instance, _, chat, thread, _ := message.ParseSID(sid)
	client := action.NewClient(ctx)
	result, err := client.CallAction(message.SID(instance, message.ChatGroup, chat, thread), telegramGetChat, 1, struct{}{})
	if errcode.Of(err) == errcode.PermissionDenied {
		result, err = client.CallAction(message.SID(instance, message.ChatChannel, chat, thread), telegramGetChat, 1, struct{}{})
	}
	if err != nil {
		return "", err
	}

	var reply struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(result, &reply); err != nil {
		return "", fmt.Errorf("decode Telegram chat type: %w", err)
	}
	if reply.Type == "" {
		return "", fmt.Errorf("telegram get_chat response has no type")
	}
	chatType := message.ChatGroup
	if reply.Type == "channel" {
		chatType = message.ChatChannel
	}
	return message.SID(instance, chatType, chat, thread), nil
}
