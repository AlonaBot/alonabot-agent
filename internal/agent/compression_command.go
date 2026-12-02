package agent

import (
	"errors"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// compressionFailure 记录压缩失败并回复友好提示，返回原错误与回复错误的合并。
func compressionFailure(c *sdk.ContinuationContext, err error) error {
	c.Logger().ErrorContext(c, "Agent could not process conversation context", "error", err)
	return errors.Join(err, c.Reply(formatErrorSummary(c, "agent.compression_error", err)))
}

// compact 处理 /compact：按正常请求的 system 区组装方式手动压缩当前会话，生成期间释放会话锁。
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
		skills, _ := a.skillSnapshotFor(c)
		skillText := ""
		if len(skills) > 0 {
			skillText = skillPrompt(skills, c.T("agent.skills.header"))
		}
		profile := ""
		if c.Config().Bool("memory_enabled") {
			profile, err = memoryText(c, db, c, userTarget)
			if err != nil {
				return memoryError(c, err)
			}
		}
		// 手动压缩复用正常请求的 Agent 段落顺序，快照只从已冻结历史读取。
		memory := ""
		if state.snapshot != nil {
			memory = state.snapshot.Content
		}
		injections, err := agentInjections(c.Config(), skillText, &memory, profile)
		if err != nil {
			return err
		}
		view := hook.RequestInput{Request: hook.RequestView{Persona: prompt}, Injections: injections}
		prefix := []provider.Message{{Role: roleSystem, Content: view.SystemText()}}
		var suffix []provider.Message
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
