package conversation

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/service"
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

	compression, err := a.Services.Compression.NewContext(t.events.Context(t.call), db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		t.reported, t.replied = err, true
		return nil, CompressionFailure(c, err)
	}
	return &historyWindow{compression: compression, settings: settings, memory: memory, profile: profile}, nil
}

// interactiveActor 让手动压缩与真实轮次按相同身份筛选工具。
func interactiveActor(c *sdk.ContinuationContext) agenttasks.Actor {
	return agenttasks.Actor{
		Creator: agenttasks.Creator{Instance: c.Instance(), User: c.User()},
		Target:  agentmessaging.Target{SID: c.Session()},
		Admin:   c.Has(permissionapi.Admin), Capabilities: c.Event().Capabilities,
	}
}

// prepareTools 绑定目标会话的发送工具，按钩子选择收窄模型可见范围。
func (t *interactive) prepareTools(skills []agentskills.Skill, selection *agentapi.ToolSelection, compression *agentcompression.Context, selected *models.Model) (*tools.Catalog, agentmemory.CapabilityScope, error) {
	a, c, call, input := t.service, t.call.Parent, t.call, t.saved.Input
	scope := agentmemory.CapabilityScope{Target: c.Session(), Profile: c.ProfileID(), Account: c.Event().AccountID}
	catalog, err := a.Services.Tools.ListTools(call, "", interactiveActor(c), skills)
	if err != nil {
		if call.Err() != nil {
			return nil, scope, call.Err()
		}
		reason := a.Services.ErrorSummary(err)
		slog.Error(fmt.Sprintf("Agent [%s] run %s could not load the tool catalog: %s", c.Instance(), t.run.ID(), reason), "error", reason)
		t.reported = err
		return nil, scope, t.reply(models.FormatServiceError(c, "agent.tools_error", err))
	}

	round, err := a.Services.Messages.NewMessageRound(call, agentmessaging.Target{SID: c.Session()}, c, input.Attachments)
	if err != nil {
		return nil, scope, err
	}

	t.saved.Round = round
	service.RestoreCapabilities(c.Config(), compression, selected, scope, &catalog, round)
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
