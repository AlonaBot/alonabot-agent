// Package builtin 集中声明内置工具并按本轮身份、目标和策略装配目录。
//
// # 包的组成
//
// [Operations] 从各阶段声明提取上报规格。[Discovery.ListTools] 绑定交互身份、技能和任务，
// [AddMessageTools] 绑定消息能力，[EnableSearch] 按需登记延迟工具入口。
// [NeedsMessageInstructions] 和 [PrepareHistory] 分别应用消息指引和历史规则。
package builtin

import (
	"context"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// declaration 只保存固定规格与构造入口。本轮的身份和资源由装配方传入。
type declaration[T any] struct {
	spec toolapi.OperationSpec
	bind func(toolapi.OperationSpec, T) tools.Tool
}

// 各组按模型取得工具的顺序排列。Shell 与外部工具一起命名，其余组在命名后追加。
var (
	taskTools    = [...]declaration[taskBinding]{scheduleTaskTool, listTasksTool, cancelTaskTool}
	messageTools = [...]messageTool{viewImageTool, renderImageTool, deleteMessageTool, editMessageTool, sendMessageTool, getMessageFormatTool}
)

// Operations 供装配层注入 Reporter，搜索入口和私有记忆入口各自独立登记。
func Operations() []toolapi.OperationSpec {
	specs := []toolapi.OperationSpec{shell.spec, readFile, applyPatch, skillTool.spec, listSkill}
	for _, tool := range taskTools {
		specs = append(specs, tool.spec)
	}
	for _, tool := range messageTools {
		specs = append(specs, tool.spec)
	}
	return specs
}

// Reporter 汇总当前身份可访问的工具，为早期本地工具分配可读名称。
type Reporter interface {
	ListTools(tools.DiscoveryContext, string, bool, ...tools.Tool) (tools.Catalog, error)
}

// Discovery 为本轮绑定工具发现入口与当前身份的任务会话。
type Discovery struct {
	Reporter   Reporter
	ForSession func(context.Context, tasks.Actor) tasks.Session
}

// ListTools 按交互身份加入主机工具，再为已发现的目录登记技能和任务工具。
func (d Discovery) ListTools(c tools.DiscoveryContext, target string, actor tasks.Actor, available []skills.Skill) (tools.Catalog, error) {
	// 1. 仅交互管理员可访问主机命令和文件，各操作独立应用策略。
	values := c.Config()
	if err := config.ValidateToolLimits(values); err != nil {
		return tools.Catalog{}, err
	}
	seconds := values.Int(config.CommandTimeoutSecondsKey)
	interactive := actor.Creator.User != ""
	allowShell := interactive && actor.Admin
	var local []tools.Tool
	if allowShell {
		local = append(local, fileTool(readFile), fileTool(applyPatch))
		local = append(local, shell.bind(shell.spec, shellBinding{workspace: memory.Workspace, seconds: seconds}))
	}
	catalog, err := d.Reporter.ListTools(c, target, interactive, local...)
	if err != nil {
		return catalog, err
	}

	// 2. 绑定已发布的技能快照和本轮任务目标。
	AddSkillTool(&catalog, available, allowShell, seconds)
	binding := taskBinding{
		admin: actor.Admin, session: actor.Target.SID,
		timezone: func() string { return c.Config().String(config.TimezoneKey) },
		service:  d.ForSession(c, actor),
	}
	for _, tool := range taskTools {
		catalog.AddLocal(tool.bind(tool.spec, binding))
	}
	return catalog, nil
}

// taskService 的创建者、会话和取消登记表均来自同一轮次。
type taskService interface {
	Schedule(tasks.Trigger, string, string) (string, error)
	List() (string, error)
	Cancel(string) error
}

type taskBinding struct {
	admin    bool
	session  string
	timezone func() string
	service  taskService
}

// MessageRound 提供当前目标的消息和图片能力，引用仅在同一账号内传递。
type MessageRound interface {
	imageViewer
	imageRenderer
	messageSender
	formatReader
	messageEditor
	messageDeleter
	CanChangeMessages(string) bool
	RememberMessages(string, []string)
	EnableFormatRestoration(toolapi.Policy)
}

type messageTool struct {
	spec         toolapi.OperationSpec
	bind         func(toolapi.OperationSpec, MessageRound, *tools.Catalog) tools.Tool
	needsRefs    bool
	bodyToolName string // 含候选正文的模型名，工具被隐藏时 Unknown 将它用作原始名称。
}

const targetInstructions = " Use only full message_refs from the current event, readable quote, confirmed delivery or the declared top-level alonabot_message_refs array of a successful chat action. Verify the sender and content first. Query history if unclear, then ask the user if still ambiguous. Never guess IDs or retry unknown results."

// AddMessageTools 先绑定目标引用和格式恢复策略，再按声明顺序加入本轮工具。
func AddMessageTools(r MessageRound, catalog *tools.Catalog) {
	// 1. 仅接受当前账号的动作回执，按本轮策略恢复格式。
	canChange := r.CanChangeMessages(catalog.AccountID)
	if canChange {
		catalog.BindMessageRefs(r.RememberMessages)
	}
	r.EnableFormatRestoration(catalog.Policy(MessageFormatOperation))

	// 2. 渲染能力在构建发送定义前启用，以便列出生成图片的来源。
	for _, tool := range messageTools {
		if tool.needsRefs && !canChange {
			continue
		}
		catalog.AddLocal(tool.bind(tool.spec, r, catalog))
	}
}

// NeedsMessageInstructions 按钩子筛选后仍可调用的原始操作键判断是否提示消息引用规则。
func NeedsMessageInstructions(catalog interface{ Contains(string) bool }) bool {
	for _, tool := range messageTools {
		if tool.needsRefs && catalog.Contains(tool.spec.Name) {
			return true
		}
	}
	return false
}

// PrepareHistory 在写入历史前按操作键或未知调用的原始模型名清除候选正文，保留其他来源的同名记录。
func PrepareHistory(calls []memory.ToolCallRecord) {
	for i := range calls {
		for _, tool := range messageTools {
			if tool.bodyToolName == "" {
				continue
			}
			if calls[i].OriginalName == tool.spec.Name || calls[i].OriginalName == tool.bodyToolName || calls[i].OriginalName == tools.HookName(tool.bodyToolName) {
				calls[i].ArgsSummary = ""
				break
			}
		}
	}
}

// AddSkillTool 绑定当前目标筛选后的同一份技能快照。
func AddSkillTool(catalog *tools.Catalog, available []skills.Skill, allowShell bool, seconds int64) {
	if len(available) != 0 {
		catalog.AddLocal(bindListSkill(available))
		catalog.AddLocal(skillTool.bind(skillTool.spec, skillBinding{
			find:  func(name string) (skills.Skill, error) { return skills.Find(available, name) },
			shell: allowShell, seconds: seconds,
		}))
	}
}
