package agent

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const (
	searchToolsName    = "search_tools"
	toolSearchPageSize = 5 // 工具搜索每页加载最多五个完整定义。
)

func (c *toolCatalog) enableSearch() {
	var definitions []provider.Tool
	c.loaded = make(map[string]bool)
	for _, definition := range c.definitions {
		if c.byName[definition.Name].local != nil {
			definitions = append(definitions, definition)
			c.loaded[definition.Name] = true
		}
	}
	search := roundTool{local: c.search, definition: provider.Tool{
		Name:        searchToolsName,
		Description: "Find Core, MCP and shell tools by keywords in their original names and descriptions. Use concise space-separated keywords, including English terms for English descriptions. Matching ignores case and ranks tools by the number of matched keywords. Each page loads up to five tools for direct calls in the next request; use the returned name to call them. Follow next_cursor with the same query for more tools. If no tools match, try different or broader keywords. Loaded tools remain available for this turn.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"cursor":{"type":"string","description":"Use next_cursor from the previous search with the same query."}},"required":["query"],"additionalProperties":false}`),
	}}
	c.byName[searchToolsName] = search
	c.loaded[searchToolsName] = true
	c.definitions = append(definitions, search.definition)
}

func (c *toolCatalog) search(arguments json.RawMessage) (string, error) {
	// 1. 模型参数在入口校验，游标始终对应相同查询的匹配偏移。
	var input struct {
		Query  string `json:"query"`
		Cursor string `json:"cursor"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New("invalid tool search arguments: " + err.Error())
	}
	keywords := strings.Fields(strings.ToLower(input.Query))
	if len(keywords) == 0 {
		return "", errcode.InvalidArgument.New("query must contain a keyword")
	}

	// 2. 内置工具已直接提供；外部工具按命中词数和原始名称稳定排序。
	type toolMatch struct {
		tool  roundTool
		score int
	}
	var matches []toolMatch
	for _, tool := range c.byName {
		if tool.original == "" {
			continue
		}
		text := strings.ToLower(tool.original + "\n" + tool.definition.Description)
		score := 0
		for _, keyword := range keywords {
			if strings.Contains(text, keyword) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, toolMatch{tool: tool, score: score})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].tool.original < matches[j].tool.original
	})
	offset := 0
	if input.Cursor != "" {
		var err error
		offset, err = strconv.Atoi(input.Cursor)
		if err != nil || offset < 0 || offset > len(matches) {
			return "", errcode.InvalidArgument.New("invalid tool search cursor")
		}
	}

	// 3. 只加载本页命中项，重复搜索保留已有定义并返回相同的完整描述。
	entries := make([]map[string]string, 0)
	end := min(offset+toolSearchPageSize, len(matches))
	for _, match := range matches[offset:end] {
		tool := match.tool
		entries = append(entries, map[string]string{"name": tool.definition.Name, "original_name": tool.original, "description": tool.definition.Description})
		if !c.loaded[tool.definition.Name] {
			c.loaded[tool.definition.Name] = true
			c.definitions = append(c.definitions, tool.definition)
		}
	}
	result := map[string]any{"tools": entries}
	if end < len(matches) {
		result["next_cursor"] = strconv.Itoa(end)
	}
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
