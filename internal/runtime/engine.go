package runtime

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Engine 组合对话所需领域对象，编排交互、任务和模型服务，锁和连接由各领域持有。
type Engine struct {
	Configuration *agentconfig.Configuration
	Memory        *memory.Store
	Skills        *skills.Directory
	Personas      *personas.Store
	Hooks         *hooks.Dispatcher
	Compression   *compression.Coordinator
	Operations    *tools.Reporter
	Turns         *TurnService
	sessions      sessionQueues // sessions 按历史键串行对话、任务与插件轮次。
}

// listTools 汇总 Core 与 MCP 目录，再由技能和任务所有者登记各自常驻工具。
func (a *Engine) listTools(c interface {
	context.Context
	Config() config.Config
	AdapterFor(string) (*sdk.AdapterClient, error)
}, actor tasks.Actor, available []skills.Skill) (tools.Catalog, error) {
	catalog, err := a.Operations.ListTools(c, adapterTarget(c, actor.Target.SID), actor.Creator.User != "", actor.Admin)
	if err != nil {
		return catalog, err
	}
	skills.AddSkillTool(c, &catalog, available)
	tasks.AddTaskTools(c, actor, &catalog)
	return catalog, nil
}

// adapterTarget 交互回调用出站调用链中的可信账号，定时任务用已配置的显式会话。
func adapterTarget(c context.Context, target string) string {
	if _, ok := c.(*sdk.ContinuationContext); ok {
		return ""
	}
	if call, ok := c.(turnCall); ok && call.parent.Event() != nil {
		return ""
	}
	return target
}
