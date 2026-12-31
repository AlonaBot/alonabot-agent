package builtin

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

const toolSearchPageSize = 5

// EnableSearch 在有延迟工具时登记搜索和转发入口，目录负责跟踪本轮加载状态。
func EnableSearch(c *tools.Catalog) {
	search := tools.NewLocal(tools.SearchToolsName, provider.Tool{
		Name:        tools.SearchToolsName,
		Description: "Search only for missing schemas. Example: ToolSearch({\"query\":\"+weather forecast\"}). Load definitions without executing them. Use select:Name1,Name2 for exact names or original_name, keywords (English or Chinese) to search, and +term to require a match. Use * or an empty query to browse. Follow next_cursor with the same query; max_results controls page size. Reuse loaded definitions while retained in history and still permitted.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"cursor":{"type":"string"},"max_results":{"type":"integer","minimum":1}},"required":["query"],"additionalProperties":false}`),
	}, func(_ context.Context, _ tools.Approval, arguments json.RawMessage) (string, error) {
		var input struct {
			Query      *string `json:"query"`
			Cursor     string  `json:"cursor"`
			MaxResults *int    `json:"max_results"`
		}
		if err := httpapi.DecodeMessageArguments(arguments, &input); err != nil {
			return "", err
		}
		if input.Query == nil {
			return "", errcode.InvalidArgument.New("query is required")
		}
		limit := toolSearchPageSize
		if input.MaxResults != nil {
			limit = *input.MaxResults
			if limit < 1 {
				return "", errcode.InvalidArgument.New("max_results must be positive")
			}
		}
		return c.Search(strings.TrimSpace(*input.Query), input.Cursor, limit)
	})
	invoke := tools.Tool{Definition: provider.Tool{
		Name:        tools.CallDeferredName,
		Description: `Execute a loaded deferred tool using its exact returned name and schema. Encode the argument object as a string. For a loaded tool with no required fields the call shape is CallDeferred({"name":"<returned name>","arguments":"{}"}). Do not search again while its schema is loaded.`,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"string"}},"required":["name","arguments"],"additionalProperties":false}`),
	}, Forward: decodeDeferred}
	c.EnableSearch(search, invoke)
}

// decodeDeferred 校验转发参数，仅接受编码为字符串的 JSON 对象。
func decodeDeferred(arguments json.RawMessage) (string, json.RawMessage, error) {
	var target struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	err := httpapi.DecodeMessageArguments(arguments, &target)
	if err == nil && (target.Name == "" || !json.Valid([]byte(target.Arguments)) || !strings.HasPrefix(strings.TrimSpace(target.Arguments), "{")) {
		err = errcode.InvalidArgument.New("name and JSON object arguments are required")
	}
	return target.Name, json.RawMessage(target.Arguments), err
}
