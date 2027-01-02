package conversation

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// Compaction 保存手动压缩前后的估算，无法压缩时给出对应提示键。
type Compaction struct {
	Notice        string
	Mode          string
	Before, After int
}

// Compact 在申请延续前复核权限，结果由命令在延续内回复。
func (a HistoryCommands) Compact(c *sdk.CommandContext, focus string, respond func(*sdk.ContinuationContext, Compaction) error) error {
	if !turn.ManagesHistory(c) {
		return turn.ErrControlDenied
	}
	return c.Continue(func(parent *sdk.ContinuationContext) error { return a.compactHistory(parent, focus, respond) })
}

// compactHistory 在锁内读取同一代次的历史与图片，准备请求和压缩期间释放锁。
func (a HistoryCommands) compactHistory(c *sdk.ContinuationContext, focus string, respond func(*sdk.ContinuationContext, Compaction) error) error {
	// 1. 校验聊天模型；持会话锁读取设置、历史和图片后立即解锁，再建立压缩上下文。
	// focus 在 truncate 模式下被拒绝，summary 模式下追加到摘要提示。
	ctx := a.Services.Bind(c)
	model := service.ChatModel(ctx)
	if model == nil {
		return respond(c, Compaction{Notice: "agent.no_model"})
	}

	db, err := gormdb.Open(c)
	if err != nil {
		return agentmemory.MemoryError(c, err)
	}

	key, err := agentmemory.ConversationKey(c)
	if err != nil {
		return CompressionFailure(c, err)
	}

	lock := a.Memory.SessionLock(key)
	lock.Lock()
	settings, err := a.Memory.Settings(c, key, db)
	var entries []agentmemory.Entry
	var images map[uint64]agentmemory.Image
	if err == nil {
		entries, err = a.Memory.ReadConversation(c, key)
	}
	if err == nil {
		images, err = a.Memory.StoredImages(c, db, key, settings.ImageCount)
	}
	lock.Unlock()
	if err != nil {
		return CompressionFailure(c, err)
	}

	events := records.New(c, "", "", ctx.Catalog.Sanitize)
	state, err := ctx.Compression.NewContext(events.Context(c), db, key, settings.ResetGeneration, c.Config(), entries, images)
	if err != nil {
		return CompressionFailure(c, err)
	}

	if focus != "" {
		if state.Policy.Mode == agentconfig.CompressionTruncate {
			return respond(c, Compaction{Notice: "agent.compact_focus"})
		}
		state.Focus = focus
	}
	state.Hooks, err = ctx.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: key, Persona: c.Config().String(agentconfig.DefaultPersonaKey)}, nil, true, events)
	if err != nil {
		return CompressionFailure(c, err)
	}

	// 2. 按正常请求的方式组装 system 区和工具定义，使它们计入预算；命令本身不写入聊天历史。
	prompt, err := ctx.Personas.PersonaPrompt(c, c.Config().String(agentconfig.DefaultPersonaKey))
	if err != nil {
		return err
	}

	skills, skillText, err := ctx.Skills.Available(ctx, c.ProfileID(), c.AdapterID())
	if err != nil {
		return err
	}

	// 手动压缩按本轮可见的笔记和档案计算预算。
	notes, err := a.Memory.MemoryText(c, db, agentmemory.ChatTarget)
	if err != nil {
		return agentmemory.MemoryError(c, err)
	}
	profile, err := a.Memory.MemoryText(c, db, agentmemory.UserTarget)
	if err != nil {
		return agentmemory.MemoryError(c, err)
	}

	injections, err := agenthooks.AgentInjections(c.Config(), skillText, &notes, profile)
	if err != nil {
		return err
	}

	view := hook.RequestView{Persona: prompt}
	var prefix []provider.Message
	var suffix []provider.Message

	catalog, err := ctx.Tools.ListTools(c, "", interactiveActor(c), skills)
	if err != nil {
		return CompressionFailure(c, err)
	}

	round, err := ctx.Messages.NewMessageRound(c, agentmessaging.Target{SID: c.Session()}, c, nil)
	if err != nil {
		return CompressionFailure(c, err)
	}
	builtin.AddMessageTools(round, &catalog)
	injections = flow.Injections(injections, round, &catalog, c.Config().Bool(agentconfig.ToolSearchKey))
	if c.Config().Bool(agentconfig.ToolSearchKey) {
		builtin.EnableSearch(&catalog)
	}
	sections, err := agenthooks.CompactPrompt(view, injections, catalog.Definitions)
	if err != nil {
		return err
	}
	state.TurnContext = sections.Turn
	state.RequestEnd = sections.RequestEnd
	prefix = []provider.Message{{Role: provider.RoleSystem, Content: sections.System}}

	// 3. 强制准备压缩请求，将前后两次估算交给命令格式化。
	request := provider.Request{MaxTokens: model.MaxOutputTokens, Tools: catalog.Definitions}
	before := ctx.Compression.Estimate(model, state.Build(model, prefix, suffix, request, false))

	events.MarkRunning()
	prepared, err := state.Prepare(model, prefix, suffix, request, true)
	events.Finish("", false, err)
	if err != nil {
		return CompressionFailure(c, err)
	}
	after := ctx.Compression.Estimate(model, prepared)

	return respond(c, Compaction{Mode: state.Policy.Mode, Before: before, After: after})
}
