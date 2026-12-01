package agent

import (
	"errors"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/provider"
)

func compressionFailure(c *sdk.ContinuationContext, err error) error {
	c.Logger().ErrorContext(c, "Agent could not process conversation context", "error", err)
	return errors.Join(err, c.Reply(formatErrorSummary(c, "agent.compression_error", err)))
}

func (a *component) compact(c *sdk.CommandContext, focus string) error {
	c.StopPropagation()
	return c.Continue(func(c *sdk.ContinuationContext) error {
		// 1. 捕获与正常聊天相同的会话身份、代次和图片，生成期间释放会话锁。
		model := a.config.model(c.Config().String("chat_model"))
		if model == nil || model.modelType != modelChat {
			return c.Reply(c.T("agent.no_model"))
		}
		db, err := gormdb.Open(c)
		if err != nil {
			return memoryError(c, err)
		}
		key := conversationKey(c)
		lock := a.sessionLock(key)
		lock.Lock()
		settings, err := a.settings(c, key, db)
		var entries []conversationEntry
		var images map[uint64]conversationImage
		if err == nil {
			entries, err = readConversation(c, key)
		}
		if err == nil {
			images, err = storedImages(c, db, key, settings.ImageCount)
		}
		lock.Unlock()
		if err != nil {
			return compressionFailure(c, err)
		}
		state, err := newCompressionContext(a, c, db, key, settings.ResetGeneration, c.Config(), entries, images)
		if err != nil {
			return compressionFailure(c, err)
		}
		if focus != "" {
			if state.policy.mode == compressionTruncate {
				return c.Reply(c.T("agent.compact_focus"))
			}
			state.policy.prompt += "\nFor this manual compaction, preserve: " + focus
		}
		// 2. 工具目录和提示词也计入预算，命令本身不写进聊天历史。
		prompt, err := a.personaPrompt(c, c.Config().String("default_persona"))
		if err != nil {
			return err
		}
		prefix := []provider.Message{{Role: roleSystem, Content: prompt}}
		skills, _ := a.skillSnapshotFor(c)
		if len(skills) > 0 {
			prefix = append(prefix, provider.Message{Role: roleSystem, Content: skillPrompt(skills, c.T("agent.skills.header"))})
		}
		profile, err := memoryText(c, db, c, userTarget)
		if err != nil {
			return memoryError(c, err)
		}
		var suffix []provider.Message
		if profile != "" {
			suffix = append(suffix, provider.Message{Role: roleSystem, Content: profile})
		}
		catalog, err := a.listTools(c, c.Logger(), taskActor{Creator: taskCreator{Instance: c.Instance(), User: c.User()}, Target: currentTaskTarget(c.Session(), c.Instance()), Admin: c.Has(sdk.Admin), Capabilities: c.Event().Capabilities}, skills)
		if err != nil {
			return compressionFailure(c, err)
		}
		round, err := newMessageRound(c, currentTaskTarget(c.Session(), c.Instance()), c, nil)
		if err != nil {
			return compressionFailure(c, err)
		}
		round.addTools(&catalog)
		request := provider.Request{MaxTokens: model.maxTokens, Tools: catalog.definitions}
		before := a.estimate(model, state.build(model, prefix, suffix, request, false))
		prepared, err := state.prepare(model, prefix, suffix, request, true)
		if err != nil {
			return compressionFailure(c, err)
		}
		after := a.estimate(model, prepared)
		if after == before {
			return c.Reply(c.T("agent.compact_unchanged"))
		}
		return c.Reply(c.T("agent.compacted", "mode", c.T("agent.compression_"+state.policy.mode), "before", before, "after", after))
	})
}
