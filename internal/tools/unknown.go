package tools

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Unknown 为模型提交的不可见名称生成标准失败，沿用调用日志和历史记录入口。
func (c *Catalog) Unknown(name string) Tool {
	return Tool{sanitize: c.sanitize, original: name, Definition: provider.Tool{Name: name}, Local: func(context.Context, Approval, json.RawMessage) (string, error) {
		return "", errcode.NotFound.New("unknown tool")
	}}
}
