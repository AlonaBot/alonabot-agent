package runtime

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// Engine 组合对话所需领域对象，编排交互、任务和模型服务，锁和连接由各领域持有。
type Engine struct {
	Configuration *agentconfig.Configuration
	Models        *models.Registry
	Memory        *memory.Store
	Skills        *skills.Directory
	Personas      *personas.Store
	Hooks         *hooks.Dispatcher
	Compression   *compression.Coordinator
	Operations    *tools.Reporter
	Turns         turn.Service
	TaskRuns      tasks.Runs
	sessions      dispatch.Queues // sessions 按历史键串行对话、任务与插件轮次。
}

// listTools 按当前调用来源选择目标并装配本轮工具目录。
func (a *Engine) listTools(c tools.DiscoveryContext, actor tasks.Actor, available []skills.Skill) (tools.Catalog, error) {
	actor.Runs = &a.TaskRuns
	return builtin.ListTools(a.Operations, c, adapterTarget(c, actor.Target.SID), actor, available)
}

// adapterTarget 交互回调用出站调用链中的可信账号，定时任务用已配置的显式会话。
func adapterTarget(c context.Context, target string) string {
	if _, ok := c.(*sdk.ContinuationContext); ok {
		return ""
	}
	if call, ok := c.(turn.Call); ok && call.Parent.Event() != nil {
		return ""
	}
	return target
}

// RegisterTurns 将插件轮次接入交互和定时任务共用的会话队列。
func (a *Engine) RegisterTurns(p *sdk.Plugin) {
	a.Turns.Register(p, a.Configuration, a.Models, a.Memory, &a.sessions, a.Compression.Estimate, a.executeTurn)
}
