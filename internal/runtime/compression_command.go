package runtime

import (
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// compressionFailure 记录上下文压缩原因并回复用户，返回实际回复结果。
func compressionFailure(c *sdk.ContinuationContext, err error) error {
	slog.Error("Agent could not process conversation context", "error", err)
	return reply.Markdown(c, models.FormatErrorSummary(c, "agent.compression_error", err))
}

// compact 按用户指定的保留重点手动压缩当前会话。
func (a *Engine) compact(c *sdk.CommandContext, args struct {
	Focus *string `arg:"focus,raw"`
}) error {
	focus := commandText(args.Focus)
	c.StopPropagation()
	if !turn.ManagesHistory(c) {
		return reply.Markdown(c, c.T("agent.missed"))
	}

	return c.Continue(func(c *sdk.ContinuationContext) error {
		// 1. 校验聊天模型；持会话锁读取设置、历史和图片后立即解锁，再建立压缩上下文。
		// focus 在 truncate 模式下被拒绝，summary 模式下追加到摘要提示。
		model := a.Models.Model(c.Config().String("chat_model"))
		if model == nil || model.ModelType != agentconfig.ModelChat {
			return reply.Markdown(c, c.T("agent.no_model"))
		}

		db, err := gormdb.Open(c)
		if err != nil {
			return agentmemory.MemoryError(c, err)
		}

		key, err := agentmemory.ConversationKey(c)
		if err != nil {
			return compressionFailure(c, err)
		}

		lock := a.Memory.SessionLock(key)
		lock.Lock()
		settings, err := a.Memory.Settings(c, key, db)
		var entries []agentmemory.Entry
		var images map[uint64]agentmemory.Image
		if err == nil {
			entries, err = agentmemory.ReadConversation(c, key)
		}
		if err == nil {
			images, err = agentmemory.StoredImages(c, db, key, settings.ImageCount)
		}
		lock.Unlock()
		if err != nil {
			return compressionFailure(c, err)
		}

		events := records.New(c, "", "", a.Models.Sanitize)
		state, err := agentcompression.NewCompressionContext(a.Compression, events.Context(c), db, key, settings.ResetGeneration, c.Config(), entries, images)
		if err != nil {
			return compressionFailure(c, err)
		}

		if focus != "" {
			if state.Policy.Mode == agentconfig.CompressionTruncate {
				return reply.Markdown(c, c.T("agent.compact_focus"))
			}
			state.Focus = focus
		}
		state.Hooks, err = a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: key, Persona: c.Config().String("default_persona")}, nil, true, events)
		if err != nil {
			return compressionFailure(c, err)
		}

		// 2. 按正常请求的方式组装 system 区和工具定义，使它们计入预算；命令本身不写入聊天历史。
		prompt, err := a.Personas.PersonaPrompt(c, c.Config().String("default_persona"))
		if err != nil {
			return err
		}

		skills := a.Skills.Available(c)
		skillText := ""
		if len(skills) > 0 {
			skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
		}

		// 手动压缩按本轮可见的笔记和档案计算预算。
		memory, err := agentmemory.MemoryText(c, db, c, agentmemory.ChatTarget)
		if err != nil {
			return agentmemory.MemoryError(c, err)
		}
		profile, err := agentmemory.MemoryText(c, db, c, agentmemory.UserTarget)
		if err != nil {
			return agentmemory.MemoryError(c, err)
		}

		injections, err := agenthooks.AgentInjections(c.Config(), skillText, &memory, profile)
		if err != nil {
			return err
		}

		view := hook.RequestView{Persona: prompt}
		var prefix []provider.Message
		var suffix []provider.Message

		catalog, err := a.listTools(c, agenttasks.Actor{Creator: agenttasks.Creator{Instance: c.Instance(), User: c.User()}, Target: agentmessaging.Target{SID: c.Session()}, Admin: c.Has(permissionapi.Admin), Capabilities: c.Event().Capabilities}, skills)
		if err != nil {
			return compressionFailure(c, err)
		}

		round, err := agentmessaging.NewMessageRound(c, agentmessaging.Target{SID: c.Session()}, c, nil)
		if err != nil {
			return compressionFailure(c, err)
		}
		builtin.AddMessageTools(round, &catalog)
		injections = runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search"))
		sections := agenthooks.PromptSections(view, injections)
		state.TurnContext = sections.Turn
		state.RequestEnd = sections.RequestEnd
		prefix = []provider.Message{{Role: provider.RoleSystem, Content: sections.System}}
		if c.Config().Bool("tool_search") {
			builtin.EnableSearch(&catalog)
		}

		// 3. 以 force 调用 prepare 至少压缩一次，回复压缩前后的估算值；估算不变时回复无变化。
		request := provider.Request{MaxTokens: model.MaxOutputTokens, Tools: catalog.Definitions}
		before := a.Compression.Estimate(model, state.Build(model, prefix, suffix, request, false))

		events.Event("run", "running")
		prepared, err := state.Prepare(model, prefix, suffix, request, true)
		events.Finish("", false, err)
		if err != nil {
			return compressionFailure(c, err)
		}
		after := a.Compression.Estimate(model, prepared)

		if after == before {
			return reply.Markdown(c, c.T("agent.compact_unchanged"))
		}
		return reply.Markdown(c, c.T("agent.compacted", "mode", reply.Escape(c.T("agent.compression_"+state.Policy.Mode)), "before", before, "after", after))
	})
}
