package tools

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// ToolSearch 查询语法中的选择、浏览及必选词标记。
const (
	searchSelectPrefix   = "select:"
	searchBrowseAll      = "*"
	searchRequiredPrefix = "+"
)

const (
	// SearchToolsName 固定模型可见的 ToolSearch 名称。
	SearchToolsName = "ToolSearch"
	// CallDeferredName 为要求预先声明函数名的模型提供固定入口。
	CallDeferredName = "CallDeferred"
)

// EnableSearch 保留所有常驻工具，在存在延迟工具时加入本轮 ToolSearch。
func (c *Catalog) EnableSearch(search, invoke Tool) {
	var definitions []provider.Tool
	c.loaded = make(map[string]bool)
	c.requested = make(map[string]bool)
	c.called = make(map[string]bool)
	deferred := false
	for _, definition := range c.Definitions {
		tool := c.ByName[definition.Name]
		deferred = deferred || tool.Visibility == VisibilityDeferred
		if tool.Visibility == VisibilityAlways {
			definitions = append(definitions, definition)
			c.loaded[definition.Name] = true
		} else if c.retained[tool.original] {
			c.loaded[definition.Name] = true
		}
	}
	c.Definitions = definitions
	if !deferred {
		return
	}
	invoke.original = invoke.Definition.Name
	for _, tool := range []Tool{search, invoke} {
		c.register(tool)
		c.loaded[tool.Definition.Name] = true
	}
}

// DeferredDirectory 列出本轮可发现的工具摘要，完整参数仅在加载后提供。
func (c *Catalog) DeferredDirectory() string {
	var names []string
	for name, tool := range c.ByName {
		if tool.Visibility == VisibilityDeferred {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	var text strings.Builder
	text.WriteString(`## Deferred tools
Call directly exposed functions by name. For a deferred action, reuse its loaded schema. Only search when the schema is missing, for example ToolSearch({"query":"select:` + names[0] + `"}). Wait for the result, then use CallDeferred with the returned name and a JSON-encoded arguments string. Check the result before continuing. Stop once the request is satisfied.
`)
	text.WriteString("<available-deferred-tools>\n")
	for _, name := range names {
		line, _, _ := strings.Cut(c.ByName[name].Definition.Description, "\n")
		summary := SafeSummary(line, resultSummaryLimit)
		text.WriteString("- " + name + ": " + summary + "\n")
	}
	text.WriteString("</available-deferred-tools>")
	return text.String()
}

type toolMatch struct {
	tool  Tool
	score int
}

// Search 按精确选择或相关性排序，加载当前页的完整定义。
func (c *Catalog) Search(query, cursor string, limit int) (string, error) {
	var matches []toolMatch

	// 1. 精确选择先验证全部名称，避免错误查询留下部分加载的工具。
	if selection, ok := strings.CutPrefix(query, searchSelectPrefix); ok {
		seen := map[string]bool{}
		for _, name := range strings.Split(selection, ",") {
			name = strings.TrimSpace(name)
			tool, found := c.deferredTool(name)
			if !found {
				return "", errcode.InvalidArgument.Errorf("unknown deferred tool %q", name)
			}
			if !seen[tool.Definition.Name] {
				matches = append(matches, toolMatch{tool: tool})
				seen[tool.Definition.Name] = true
			}
		}
		limit = len(matches)
	} else {
		terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '_' })
		browse := query == "" || query == searchBrowseAll
		for _, tool := range c.ByName {
			if tool.Visibility != VisibilityDeferred {
				continue
			}
			score := 0
			required := true
			name := strings.ToLower(tool.Definition.Name + " " + tool.original)
			description := strings.ToLower(tool.Definition.Description)
			for _, term := range terms {
				word, mustMatch := strings.CutPrefix(term, searchRequiredPrefix)
				if word == "" {
					continue
				}
				wordScore := keywordScore(word, name)*4 + keywordScore(word, description)
				if mustMatch && wordScore == 0 {
					required = false
					break
				}
				score += wordScore
			}
			if required && (browse || score > 0) {
				matches = append(matches, toolMatch{tool: tool, score: score})
			}
		}
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].score != matches[j].score {
				return matches[i].score > matches[j].score
			}
			return matches[i].tool.Definition.Name < matches[j].tool.Definition.Name
		})
	}

	// 2. 校验分页偏移，重复加载保留本轮已有定义。
	offset := 0
	if cursor != "" {
		var err error
		offset, err = strconv.Atoi(cursor)
		if err != nil || offset < 0 || offset > len(matches) {
			return "", errcode.InvalidArgument.New("invalid tool search cursor")
		}
	}
	end := offset + min(limit, len(matches)-offset)
	entries := make([]map[string]any, 0, end-offset)
	for _, match := range matches[offset:end] {
		tool := match.tool
		entries = append(entries, map[string]any{"input_schema": tool.Definition.InputSchema, "name": tool.Definition.Name, "original_name": tool.original, "description": tool.Definition.Description})
		c.requested[tool.original] = true
		c.loaded[tool.Definition.Name] = true
	}
	result := map[string]any{"tools": entries}
	if end < len(matches) {
		result["next_cursor"] = strconv.Itoa(end)
	}
	encoded, err := json.Marshal(result)
	return string(encoded), err
}

// RestoreTools 只接受可在本轮目录中重新查找的历史身份，不信任历史中的旧定义。
func (c *Catalog) RestoreTools(allowedHistory map[string]bool) {
	c.retained = allowedHistory
}

// HookDefinitions 让请求钩子仍可逐个筛选已加载工具，供应商仅收到常驻定义。
func (c *Catalog) HookDefinitions() []provider.Tool {
	if c.loaded == nil {
		return c.Definitions
	}
	definitions := slices.Clone(c.Definitions)
	for _, name := range slices.Sorted(maps.Keys(c.loaded)) {
		if tool := c.ByName[name]; tool.Visibility == VisibilityDeferred {
			definitions = append(definitions, tool.Definition)
		}
	}
	return definitions
}

// visibleSearchTools 只认仍有完整参数定义的搜索结果，普通工具输出和压缩摘要不参与判断。
func visibleSearchTools(messages []provider.Message) map[string]bool {
	visible := make(map[string]bool)
	for i, message := range messages {
		for _, result := range message.ToolResults {
			name, err := provider.ToolCallName(messages[:i], result.ToolCallID)
			if err != nil || name != SearchToolsName {
				continue
			}
			var page struct {
				Tools []struct {
					Name        string          `json:"name"`
					InputSchema json.RawMessage `json:"input_schema"`
				} `json:"tools"`
			}
			if json.Unmarshal([]byte(result.Content), &page) != nil {
				continue
			}
			for _, tool := range page.Tools {
				if len(tool.InputSchema) > 0 && tool.InputSchema[0] == '{' {
					visible[tool.Name] = true
				}
			}
		}
	}
	return visible
}

// RequestTools 按候选历史、本轮加载和使用记录及钩子选择筛选工具。
// 前两项返回值是提交给模型的常驻定义和允许调用的延迟工具名称。
// 第三项是当前消息中缺失的延迟工具说明与参数定义。
// 历史只提供工具身份，参数定义取自本轮可信目录。
func (c *Catalog) RequestTools(history map[string]bool, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
	var fixed []provider.Tool
	var allowed []string
	var restored strings.Builder
	visible := visibleSearchTools(working)
	for _, d := range definitions {
		t := c.ByName[d.Name]
		if t.Visibility != VisibilityDeferred {
			fixed = append(fixed, d)
			continue
		}
		retained := c.retained[t.original] && history[t.original]
		if !retained && !c.requested[t.original] && !c.called[t.original] {
			continue
		}
		if !visible[d.Name] {
			restored.WriteString("\n" + d.Name + ": " + d.Description + "\ninput_schema: " + string(d.InputSchema))
		}
		allowed = append(allowed, d.Name)
	}
	return fixed, allowed, restored.String()
}

// RecordUse 让本轮成功使用过的工具不随上一轮保留历史缩减而卸载。
func (c *Catalog) RecordUse(tool string) {
	if c.called != nil {
		c.called[tool] = true
	}
}

// RequestedTools 返回本轮通过搜索加载的原始身份，按稳定顺序写入历史。
func (c *Catalog) RequestedTools() []string {
	return slices.Sorted(maps.Keys(c.requested))
}

// ToolForCall 校验请求钩子的选择与加载状态。仅展开执行副本，协议重放仍使用模型原始调用。
func (c *Catalog) ToolForCall(call *provider.ToolCall, allowed *[]string) (Tool, bool) {
	if allowed != nil && !slices.Contains(*allowed, call.Name) {
		return c.Unknown(call.Name), false
	}
	forward := c.ByName[call.Name].Forward
	if forward != nil {
		name, arguments, err := forward(call.Arguments)
		if err != nil {
			invalid := c.ByName[call.Name]
			invalid.Local = func(context.Context, Approval, json.RawMessage) (AgentToolResult, error) {
				return AgentToolResult{}, err
			}
			return invalid, true
		}
		if target, found := c.deferredTool(name); found {
			name = target.Definition.Name
		}
		call.Name, call.Arguments = name, arguments
	}
	tool, ok := c.loadedTool(call.Name)
	if !ok || (forward != nil && (tool.Visibility != VisibilityDeferred || !slices.Contains(*allowed, call.Name))) {
		return c.Unknown(call.Name), false
	}
	if tool.ForRequest != nil && allowed != nil {
		// 请求钩子按模型名筛选，能力依赖按目录中的真实操作键匹配。
		names := *allowed
		tool.Local = tool.ForRequest(func(operation string) bool {
			for _, name := range names {
				if candidate, found := c.loadedTool(name); found && candidate.original == operation {
					return true
				}
			}
			return false
		})
	}
	return tool, true
}

// loadedTool 按模型名查找本轮可执行的工具，调用目标与依赖使用同一加载规则。
func (c *Catalog) loadedTool(name string) (Tool, bool) {
	tool, ok := c.ByName[name]
	return tool, ok && (c.loaded == nil || c.loaded[name])
}

// deferredTool 按可读名称或原始名称查找延迟工具，搜索和调用使用同一规则。
func (c *Catalog) deferredTool(name string) (Tool, bool) {
	if tool, ok := c.ByName[name]; ok {
		return tool, tool.Visibility == VisibilityDeferred
	}
	for _, tool := range c.ByName {
		if tool.Visibility == VisibilityDeferred && tool.original == name {
			return tool, true
		}
	}
	return Tool{}, false
}

// keywordScore 优先整词命中；CJK 查询兼顾词片段与单字检索。
func keywordScore(term, text string) int {
	if strings.Contains(text, term) {
		return 4
	}
	runes := []rune(term)
	score := 0
	for index, r := range runes {
		if !unicode.Is(unicode.Han, r) && !unicode.Is(unicode.Hiragana, r) && !unicode.Is(unicode.Katakana, r) && !unicode.Is(unicode.Hangul, r) {
			continue
		}
		if index+1 < len(runes) && strings.Contains(text, string(runes[index:index+2])) {
			score += 2
		}
	}
	return score
}
