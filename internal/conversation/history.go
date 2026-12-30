package conversation

import (
	"errors"
	"fmt"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"log/slog"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// historyWindow 来自同一次会话锁内的读取，供每个候选模型构造请求。
type historyWindow struct {
	compression     *agentcompression.Context
	settings        agentmemory.Settings
	memory, profile string
}

// history 在同一把锁内复核代次并读取历史与记忆，避免钩子期间的重置被旧消息覆盖。
func (t *interactive) history() (*historyWindow, error) {
	a, c, session, db := t.service, t.call.Parent, t.session, t.db
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	settings, err := a.Memory.Settings(c, session, db)
	if err == nil {
		err = t.call.Target.CheckSettings(settings)
	}
	if err != nil {
		lock.Unlock()
		return nil, err
	}
	history, memory, profile, err := a.Memory.ConversationMemory(c, db, session, true)
	if err != nil {
		lock.Unlock()
		t.reported, t.replied = err, true
		return nil, agentmemory.MemoryError(c, err)
	}

	images, err := a.Memory.StoredImages(c, db, session, settings.ImageCount)
	lock.Unlock()
	if err != nil {
		return nil, err
	}

	compression, err := a.Window(t.events.Context(t.call), db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		t.reported, t.replied = err, true
		return nil, CompressionFailure(c, err)
	}
	return &historyWindow{compression: compression, settings: settings, memory: memory, profile: profile}, nil
}

// prepareTools 绑定目标会话的发送工具，按钩子选择收窄模型可见范围。
func (t *interactive) prepareTools(skills []agentskills.Skill, selection *agentapi.ToolSelection, compression *agentcompression.Context, selected *models.Model) (*tools.Catalog, agentmemory.CapabilityScope, error) {
	a, c, call, input := t.service, t.call.Parent, t.call, t.saved.Input
	scope := agentmemory.CapabilityScope{Target: c.Session(), Profile: c.ProfileID(), Account: c.Event().AccountID}
	catalog, err := a.ListTools(call, "", agenttasks.Actor{Creator: agenttasks.Creator{Instance: c.Instance(), User: c.User()}, Target: agentmessaging.Target{SID: c.Session()}, Admin: c.Has(permissionapi.Admin), Capabilities: c.Event().Capabilities}, skills)
	if err != nil {
		if call.Err() != nil {
			return nil, scope, call.Err()
		}
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] run %s could not load the tool catalog: %s", c.Instance(), t.run.ID(), reason), "error", reason)
		t.reported = err
		return nil, scope, t.reply(models.FormatServiceError(c, "agent.tools_error", err))
	}

	round, err := a.NewMessageRound(call, agentmessaging.Target{SID: c.Session()}, c, input.Attachments)
	if err != nil {
		return nil, scope, err
	}

	t.saved.Round = round
	knownTools, knownFormats := agentmemory.RetainedCapabilities(compression.RetainedHistory(selected), scope)
	if c.Config().Bool(agentconfig.ToolSearchKey) {
		catalog.RestoreTools(knownTools)
		compression.RetainTools = func(history []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			retained, _ := agentmemory.RetainedCapabilities(history, scope)
			return catalog.RequestTools(retained, definitions, working)
		}
	}
	round.RestoreFormats(knownFormats)
	round.RestoreMessages(compression.RetainedHistory(selected))
	round.RememberMessages(input.MessageAccount, input.MessageRefs)
	builtin.AddMessageTools(round, &catalog)
	round.OnDelivery = t.hooks.Delivery

	if selection != nil {
		if err := agenthooks.FilterRunTools(&catalog, selection.Names); err != nil {
			if call.Err() != nil {
				return nil, scope, call.Err()
			}
			return nil, scope, errors.Join(err, t.reply(models.FormatServiceError(c, "agent.hook_error", err)))
		}
	}
	if c.Config().Bool(agentconfig.ToolSearchKey) {
		builtin.EnableSearch(&catalog)
	}
	return &catalog, scope, nil
}
