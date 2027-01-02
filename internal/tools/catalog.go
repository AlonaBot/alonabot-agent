package tools

import (
	"slices"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Catalog 保存本轮工具目录、有效策略及已加载定义，搜索加载持续到轮次结束。
type Catalog struct {
	Definitions []provider.Tool
	AdapterID   string // 当前目标发现的适配器。
	AccountID   string // 当前目标从发现取得的可信账号，仅用于隔离历史能力。
	ByName      map[string]Tool
	loaded      map[string]bool // 开启搜索时记录本轮已提供给模型的工具。
	requested   map[string]bool // 本轮搜索明确加载的原始工具身份，不把恢复的身份无限续期。
	called      map[string]bool // 本轮实际使用的工具，可独立于更早的历史条目继续执行。
	retained    map[string]bool // 先前在同一目标与 Profile 下加载或调用的身份。
	sanitize    func(string) string
	policies    map[string]toolapi.Policy // 本轮 Profile 下 Agent 自身操作的策略。
	unpublished []toolapi.OperationSpec   // 本代次首次同步成功前，按内置声明补足默认确认。
}

// Contains 报告当前目录仍包含该操作，包括钩子的收窄结果。
func (c *Catalog) Contains(operation string) bool {
	for _, tool := range c.ByName {
		if tool.original == operation {
			return true
		}
	}
	return false
}

// Policy 返回本轮读取的操作策略；具体执行仍由 Core 复核。
func (c *Catalog) Policy(operation string) toolapi.Policy {
	return c.policies[operation]
}

// bindLocal 先排除策略禁止的工具，强制确认由 register 在上报完成后绑定。
func (c *Catalog) bindLocal(tool Tool) (Tool, bool) {
	policy := c.Policy(tool.original)
	if policy == toolapi.PolicyDeny || tool.Enable != nil && !tool.Enable() {
		return Tool{}, false
	}
	tool.Enable = nil
	tool.confirm = policy == toolapi.PolicyConfirm
	return tool, true
}

// AddLocal 在已有目录后追加本轮允许的本地工具。
func (c *Catalog) AddLocal(tool Tool) {
	if bound, ok := c.bindLocal(tool); ok {
		c.register(bound)
	}
}

// register 按装配顺序登记已确定名称和权限的工具，绑定本轮脱敏规则。
func (c *Catalog) register(tool Tool) {
	if tool.Local != nil {
		tool.forceConfirm = slices.ContainsFunc(c.unpublished, func(spec toolapi.OperationSpec) bool {
			return spec.Name == tool.original && spec.DefaultPolicy == toolapi.DefaultConfirm
		})
	}
	tool.sanitize = c.sanitize
	c.ByName[tool.Definition.Name] = tool
	c.Definitions = append(c.Definitions, tool.Definition)
}
