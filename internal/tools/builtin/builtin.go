// Package builtin 集中声明内置工具并按本轮身份、目标和策略装配目录。
//
// # 包的组成
//
// [Operations] 列出本地策略键；[RegisterMemory] 登记私有入口；[ListTools] 构造基础目录；
// [AddMessageTools] 绑定当前消息轮次；[EnableSearch] 按需登记延迟工具入口。
package builtin

import (
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Agent 自身执行的操作名，上报、策略查询和确认使用同一个值。
const (
	shellOperation = "agent/shell"
	// renderImageOperation 控制向受限渲染服务提交文档。
	renderImageOperation = "agent/render_image"
	// viewImageOperation 控制模型主动查看本轮图片。
	viewImageOperation = "agent/view_image"
	// sendMessageOperation 保留富消息发送的 Core 策略键。
	sendMessageOperation   = "agent/send_message"
	deleteMessageOperation = "agent/delete_message"
	editMessageOperation   = "agent/edit_message"
	// MessageFormatOperation 保留消息格式查询的 Core 策略键。
	MessageFormatOperation = "agent/get_message_format"
	// loadSkillOperation 保留读取技能和执行技能脚本的 Core 策略键。
	loadSkillOperation = "agent/load_skill"
	// scheduleTaskOperation 保留创建任务的 Core 策略键。
	scheduleTaskOperation = "agent/schedule_task"
	// listTasksOperation 保留查询任务的 Core 策略键。
	listTasksOperation = "agent/list_tasks"
	// cancelTaskOperation 保留取消任务的 Core 策略键。
	cancelTaskOperation = "agent/cancel_task"
)

// Operations 列出不依赖外部连接的操作。
var Operations = []toolapi.OperationSpec{
	{Name: renderImageOperation, Description: "Render a document as an image", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: viewImageOperation, Description: "Inspect images from the current turn", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: shellOperation, Description: "Run a shell command on the Agent host", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	{Name: sendMessageOperation, Description: "Send a message through the active adapter", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: deleteMessageOperation, Description: "Delete a message", DefaultPolicy: toolapi.DefaultConfirm, Effect: toolapi.Destructive},
	{Name: editMessageOperation, Description: "Edit a message", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: MessageFormatOperation, Description: "Read the message formats supported by the adapter", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: loadSkillOperation, Description: "Read installed skills and run their scripts", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	{Name: scheduleTaskOperation, Description: "Create a scheduled task", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: listTasksOperation, Description: "List scheduled tasks", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: cancelTaskOperation, Description: "Cancel a scheduled task", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
}

// ListTools 按交互身份加入 Shell，再为已发现的目录登记技能和任务工具。
func ListTools(reporter *tools.Reporter, c tools.DiscoveryContext, target string, actor tasks.Actor, available []skills.Skill) (tools.Catalog, error) {
	if err := config.ValidateToolLimits(c.Config()); err != nil {
		return tools.Catalog{}, err
	}
	seconds := c.Config().Int("command_timeout_seconds")
	interactive := actor.Creator.User != ""
	var local []tools.Tool
	if interactive && actor.Admin {
		local = append(local, shellTool(seconds))
	}
	catalog, err := reporter.ListTools(c, target, interactive, local...)
	if err != nil {
		return catalog, err
	}
	addSkillTool(&catalog, available, interactive && actor.Admin, seconds)
	addTaskTools(c, actor, &catalog)
	return catalog, nil
}
