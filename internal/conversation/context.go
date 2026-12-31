package conversation

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
)

// Context 读取会话的人格、近期历史与模型信息，不启动轮次也不写入历史。
func (a *Responses) Context(c *sdk.RPCContext, request agentapi.ContextRequest) (agentapi.Context, error) {
	// 1. 仅允许插件调用方读取，缺省读取调用方自身会话。
	if c.Caller() == "" {
		return agentapi.Context{}, errcode.PermissionDenied.New("agent context access denied")
	}
	session := request.Session
	if session == "" {
		session = c.Session()
	}
	if session == "" {
		return agentapi.Context{}, errcode.FailedPrecondition.New("agent context requires a session")
	}

	// 2. 只有调用方自身会话才有可信成员身份和可读历史，跨会话查询仅接受群聊 SID。
	inherited := session == c.Session()
	key := session
	if inherited {
		var err error
		if key, err = agentmemory.ConversationKey(c); err != nil {
			return agentapi.Context{}, err
		}
	} else if _, chatType, _, _, err := message.ParseSID(session); err != nil {
		return agentapi.Context{}, err
	} else if chatType != message.ChatGroup {
		return agentapi.Context{}, errcode.Unsupported.New("agent context only supports group chats for other sessions")
	} else if err := a.CheckSession(c, session); err != nil {
		return agentapi.Context{}, err
	}

	db, err := gormdb.Open(c)
	if err != nil {
		return agentapi.Context{}, err
	}
	lock := a.Memory.SessionLock(key)
	lock.Lock()
	settings, err := a.Memory.Settings(c, key, db)
	var entries []agentmemory.Entry
	if err == nil && inherited {
		entries, err = a.Memory.ReadConversation(c, key)
	}
	lock.Unlock()
	if err != nil {
		return agentapi.Context{}, err
	}

	persona := c.Config().String(agentconfig.DefaultPersonaKey)
	prompt, err := a.Services.Personas.PersonaPrompt(c, persona)
	if err != nil {
		return agentapi.Context{}, err
	}
	result := agentapi.Context{PersonaName: persona, PersonaPrompt: prompt, ConfiguredModel: c.Config().String(agentconfig.ChatModelKey), LastUsedModel: settings.LastUsedModel}

	// 3. 自身会话复用压缩上下文选择下一轮模型可见的摘要与历史，图片以占位文本返回。
	if inherited {
		compressionContext, err := a.Services.Compression.NewContext(c, db, key, settings.ResetGeneration, c.Config(), entries, nil)
		if err != nil {
			return agentapi.Context{}, err
		}
		contextWindow := 0
		if selected := service.ChatModel(a.Services.Bind(c)); selected != nil {
			contextWindow = selected.ContextWindow
			result.ReasoningEffort = selected.ReasoningLevel(settings.ReasoningLevels[selected.Name])
		}
		// 容量未知时 Prepare 按历史条数发送且不带摘要，这里同样不返回摘要。
		if contextWindow != 0 {
			result.Summary = compressionContext.Summary
		}
		result.RecentMessages = modelMessages(compressionContext.HistoryMessages(contextWindow))
	}

	return result, nil
}

// modelMessages 把历史模型消息转换为 SDK 的纯文本消息，图片占位已由重放附在正文中。
func modelMessages(messages []provider.Message) []llm.Message {
	result := make([]llm.Message, 0, len(messages))
	for _, entry := range messages {
		result = append(result, llm.Message{Role: llm.Role(entry.Role), Content: llm.User(entry.Content).Content})
	}
	return result
}
