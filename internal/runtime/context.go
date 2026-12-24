package runtime

import (
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/generation"
)

// Context 读取会话的人格、近期历史、公开归档与模型信息，不启动轮次也不写入历史。
func (a *Engine) Context(c *sdk.RPCContext, request agentapi.ContextRequest) (agentapi.Context, error) {
	// 1. 按 hook_allowed_plugins 校验插件准入，缺省读取调用方自身会话。
	if err := a.allowContext(c); err != nil {
		return agentapi.Context{}, err
	}
	session := request.Session
	if session == "" {
		session = c.Session()
	}
	if session == "" {
		return agentapi.Context{}, errcode.FailedPrecondition.New("agent context requires a session")
	}

	// 2. 只有调用方自身会话才有可信成员身份和可读历史；其他会话沿用群聊前文姿态，只允许群聊 SID 读归档。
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
		return agentapi.Context{}, errcode.Unsupported.New("agent context reads archived messages of other sessions only for group chats")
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
		entries, err = agentmemory.ReadConversation(c, key)
	}
	lock.Unlock()
	if err != nil {
		return agentapi.Context{}, err
	}

	persona := c.Config().String("default_persona")
	prompt, err := a.Personas.PersonaPrompt(c, persona)
	if err != nil {
		return agentapi.Context{}, err
	}
	result := agentapi.Context{PersonaName: persona, PersonaPrompt: prompt, ConfiguredModel: c.Config().String("chat_model"), LastUsedModel: settings.LastUsedModel}

	// 3. 自身会话复用压缩上下文选择下一轮模型可见的摘要与历史，图片以占位文本返回。
	if inherited {
		compressionContext, err := agentcompression.NewCompressionContext(a.Compression, c, db, key, settings.ResetGeneration, c.Config(), entries, nil)
		if err != nil {
			return agentapi.Context{}, err
		}
		contextWindow := 0
		if selected := a.Models.Model(c.Config().String("chat_model")); selected != nil && selected.ModelType == agentconfig.ModelChat {
			contextWindow = selected.ContextWindow
			result.ReasoningEffort = selected.ReasoningLevel(settings.ReasoningLevels[selected.Name])
		}
		// 容量未知时 Prepare 按历史条数发送且不带摘要，这里同样不返回摘要。
		if contextWindow != 0 {
			result.Summary = compressionContext.Summary
		}
		result.RecentMessages = modelMessages(compressionContext.HistoryMessages(contextWindow))
	}

	// 4. 归档按公开前文窗口读取，可用状态告诉调用方本会话是否有长期归档覆盖。
	records, available, err := agentmessaging.ArchiveWindow(c, session, "", false, settings.ArchiveSince, time.Now(), "", entries)
	if err != nil {
		return agentapi.Context{}, err
	}
	result.ArchiveAvailable = available
	if result.ArchivedMessages, err = agentmessaging.ArchiveMessages(records); err != nil {
		return agentapi.Context{}, err
	}

	return result, nil
}

// allowContext 按 hook_allowed_plugins 校验插件能否读取会话上下文。
func (a *Engine) allowContext(c *sdk.RPCContext) error {
	return generation.AllowPlugins(c.Caller(), a.Configuration.HookAllowedPlugins, "agent context access denied")
}

// modelMessages 把历史模型消息转换为 SDK 的纯文本消息，图片占位已由重放附在正文中。
func modelMessages(messages []provider.Message) []llm.Message {
	result := make([]llm.Message, 0, len(messages))
	for _, entry := range messages {
		result = append(result, llm.Message{Role: llm.Role(entry.Role), Text: entry.Content})
	}
	return result
}
