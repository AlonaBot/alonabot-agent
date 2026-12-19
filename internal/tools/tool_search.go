package tools

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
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
	CallDeferredName   = "CallDeferred"
	toolSearchPageSize = 5
)

// EnableSearch 保留所有常驻工具，在存在延迟工具时加入本轮 ToolSearch。
func (c *Catalog) EnableSearch() {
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
	search := Tool{original: SearchToolsName, Visibility: VisibilityAlways, Local: c.search, Definition: provider.Tool{
		Name:        SearchToolsName,
		Description: "Load deferred tools for this turn. Use select:Name1,Name2 for exact names or original_name, keywords (English or Chinese) to search, and +term to require a match. Use * or an empty query to browse. Follow next_cursor with the same query; max_results controls page size. Use CallDeferred with the returned name and arguments matching input_schema. Loaded tools stay available in this conversation while retained in history and still permitted.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"cursor":{"type":"string"},"max_results":{"type":"integer","minimum":1}},"required":["query"],"additionalProperties":false}`),
	}}
	search.sanitize = c.sanitize
	c.ByName[SearchToolsName] = search
	c.loaded[SearchToolsName] = true
	c.Definitions = append(c.Definitions, search.Definition)
	invoke := Tool{original: CallDeferredName, Visibility: VisibilityAlways, Definition: provider.Tool{
		Name:        CallDeferredName,
		Description: `Call a loaded deferred tool by name. Pass arguments as a JSON object encoded as a string.`,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"string"}},"required":["name","arguments"],"additionalProperties":false}`),
	}}
	c.ByName[CallDeferredName] = invoke
	c.loaded[CallDeferredName] = true
	c.Definitions = append(c.Definitions, invoke.Definition)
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

// search 校验模型查询，按精确选择或相关性排序加载当前页的完整定义。
func (c *Catalog) search(_ Approval, arguments json.RawMessage) (string, error) {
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
	query := strings.TrimSpace(*input.Query)
	var matches []toolMatch

	// 1. 精确选择先验证全部名称，避免错误查询留下部分加载的工具。
	if selection, ok := strings.CutPrefix(query, searchSelectPrefix); ok {
		seen := map[string]bool{}
		for _, name := range strings.Split(selection, ",") {
			name = strings.TrimSpace(name)
			found := false
			for _, tool := range c.ByName {
				if tool.Visibility == VisibilityDeferred && (tool.Definition.Name == name || tool.original == name) {
					if !seen[tool.Definition.Name] {
						matches = append(matches, toolMatch{tool: tool})
						seen[tool.Definition.Name] = true
					}
					found = true
					break
				}
			}
			if !found {
				return "", errcode.InvalidArgument.Errorf("unknown deferred tool %q", name)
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
	if input.Cursor != "" {
		var err error
		offset, err = strconv.Atoi(input.Cursor)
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

// RequestTools 按候选历史和钩子选择恢复可调用身份。历史只存身份，参数取自本轮可信目录。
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
	forward := c.loaded != nil && call.Name == CallDeferredName
	if forward {
		var target struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		err := httpapi.DecodeMessageArguments(call.Arguments, &target)
		if err == nil && (target.Name == "" || !json.Valid([]byte(target.Arguments)) || !strings.HasPrefix(strings.TrimSpace(target.Arguments), "{")) {
			err = errcode.InvalidArgument.New("name and JSON object arguments are required")
		}
		if err != nil {
			invalid := c.ByName[CallDeferredName]
			invalid.sanitize = c.sanitize
			invalid.Local = func(Approval, json.RawMessage) (string, error) { return "", err }
			return invalid, true
		}
		call.Name, call.Arguments = target.Name, json.RawMessage(target.Arguments)
	}
	tool, ok := c.ByName[call.Name]
	if !ok || (c.loaded != nil && !c.loaded[call.Name]) || (forward && (tool.Visibility != VisibilityDeferred || !slices.Contains(*allowed, call.Name))) {
		return c.Unknown(call.Name), false
	}
	return tool, true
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
