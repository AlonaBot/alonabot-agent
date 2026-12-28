package tools

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Unknown 为模型提交的不可见名称生成标准失败，沿用调用日志和历史记录入口。目录里尚未加载的延迟工具会附上加载方法。
func (c *Catalog) Unknown(name string) Tool {
	err := errcode.NotFound.New("unknown tool")
	if tool, found := c.deferredTool(name); found && c.loaded != nil && !c.loaded[tool.Definition.Name] {
		err = errcode.NotFound.Errorf("tool is not loaded: call %s with query %q first, then use %s", SearchToolsName, searchSelectPrefix+tool.Definition.Name, CallDeferredName)
	}
	return Tool{sanitize: c.sanitize, original: name, Definition: provider.Tool{Name: name}, Local: func(context.Context, Approval, json.RawMessage) (AgentToolResult, error) {
		return AgentToolResult{}, err
	}}
}
