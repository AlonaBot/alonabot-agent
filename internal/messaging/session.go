package messaging

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
)

// telegramChannelType 标识 Telegram get_chat 的频道类型。
const telegramChannelType = "channel"

const telegramGetChat = "telegram.get_chat"

// legacyTaskSID 还原旧任务地址，负数 Telegram 会话保留待确认的类型状态。
func legacyTaskSID(instance, previousChat, thread string) (sid string, needsChatType bool, err error) {
	platform, encoded, ok := strings.Cut(previousChat, ":")
	chat := agentmemory.LegacySessionUnescape.Replace(encoded)
	if !ok || platform == "" || chat == "" || strings.ContainsRune(encoded, '#') || agentmemory.LegacySessionEscape.Replace(chat) != encoded {
		return "", false, fmt.Errorf("invalid stored task chat %q", previousChat)
	}

	chatType := message.ChatUnspecified
	scene, id, hasScene := strings.Cut(chat, ":")
	switch {
	case platform == agentmemory.TelegramPlatform:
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
		case platform == agentmemory.QQPlatform && scene == agentmemory.QQPrivateScene:
			chatType, chat = message.ChatPrivate, id
		case platform == agentmemory.QQPlatform && scene == agentmemory.QQDirectScene:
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

// ResolveTelegramTaskSID 查询旧地址的真实类型。若群目标不能发现目录，只在频道目标独立通过准入后查询。
func ResolveTelegramTaskSID(ctx *sdk.TaskContext, sid string) (string, error) {
	instance, _, chat, thread, _ := message.ParseSID(sid)
	client, catalog, err := telegramTaskTarget(ctx, message.SID(instance, message.ChatGroup, chat, thread))
	if errcode.Of(err) == errcode.PermissionDenied {
		client, catalog, err = telegramTaskTarget(ctx, message.SID(instance, message.ChatChannel, chat, thread))
	}
	if err != nil {
		return "", err
	}
	const lookupVersion = 1
	if _, available := catalog.Action(telegramGetChat, lookupVersion); !available {
		return "", errcode.PermissionDenied.New("telegram get_chat is unavailable for this task target")
	}
	result, err := client.Call(telegramGetChat, lookupVersion, struct{}{})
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
	if reply.Type == telegramChannelType {
		chatType = message.ChatChannel
	}
	return message.SID(instance, chatType, chat, thread), nil
}

// telegramTaskTarget 发现候选会话的已授权动作并绑定该实例代次。
func telegramTaskTarget(ctx *sdk.TaskContext, sid string) (*platformapi.Client, *platformapi.Catalog, error) {
	client, err := ctx.AdapterFor(sid)
	if err != nil {
		return nil, nil, err
	}
	catalog, err := client.Discover()
	return client, catalog, err
}
