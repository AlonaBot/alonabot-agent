package compression

import (
	"slices"

	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// CloneMessages 复制消息及可被摘要改写的工具结果切片，其余载荷沿用只读引用。
func CloneMessages(messages []provider.Message) []provider.Message {
	cloned := slices.Clone(messages)
	for i := range cloned {
		cloned[i].ToolResults = slices.Clone(cloned[i].ToolResults)
	}
	return cloned
}

// visibleHistory 在常规模式下跳过检查点覆盖的历史，按条数裁剪时从用户消息开始。legacy 模式直接截取末尾若干条。
func (s *Context) visibleHistory(legacy bool) []agentmemory.Entry {
	history := s.History
	if !legacy {
		start := 0
		for start < len(history) && history[start].Seq <= s.covered {
			start++
		}
		history = history[start:]
	}

	if legacy || s.Policy.Mode == agentconfig.CompressionTruncate {
		count := s.Policy.HistoryEntries
		if len(history) > count {
			start := len(history) - count
			if !legacy {
				for start < len(history) && history[start].Role != provider.RoleUser {
					start++
				}
			}
			history = history[start:]
		}
	}

	return history
}

// RetainedHistory 返回当前模型可重放的历史条目，未配置上下文窗口时仅按条数截取。
func (s *Context) RetainedHistory(model *models.Model) []agentmemory.Entry {
	return s.visibleHistory(model.ContextWindow == 0)
}

// appendInput 将请求专用段落计入固定预算，放在工具往返之前。
func (s *Context) appendInput(messages, suffix []provider.Message) []provider.Message {
	messages = append(messages, suffix...)
	if s.TurnContext != "" {
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: s.TurnContext})
	}
	return messages
}

// Build 依次组装固定前缀、摘要、历史、本轮输入、工具活动和当前时间。配置了 RetainTools 时，根据保留的历史和工具活动重选工具并更新 DeferredNames。
func (s *Context) Build(model *models.Model, prefix, suffix []provider.Message, request provider.Request, legacy bool) provider.Request {
	messages := slices.Clone(prefix)
	if !legacy && s.Summary != "" {
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: "[Earlier conversation summary]\n" + s.Summary})
	}
	history := s.visibleHistory(legacy)
	var restored string
	if s.RetainTools != nil {
		request.Tools, s.DeferredNames, restored = s.RetainTools(history, request.Tools, s.Working)
	}
	for _, entry := range history {
		messages = append(messages, agentmemory.ReplayEntry(entry, s.images, model.AcceptsImages())...)
	}
	messages = s.appendInput(messages, suffix)
	if restored != "" {
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: "[Loaded tools for CallDeferred]" + restored})
	}
	if s.WorkingSummary != "" {
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: "[Earlier tool activity]\n" + s.WorkingSummary})
	}
	request.Messages = append(messages, s.Working...)
	if s.RequestEnd != "" {
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, Content: s.RequestEnd})
	}

	return request
}

// FullHistory 返回压缩前的完整历史消息，供钩子视图使用；一条带工具记录的历史可能对应两条消息。
func (s *Context) FullHistory() []provider.Message {
	var messages []provider.Message
	for _, entry := range s.History {
		messages = append(messages, agentmemory.ReplayEntry(entry, s.images, true)...)
	}
	return messages
}

// HistoryMessages 按下一轮请求的顺序返回摘要之后的历史消息，图片以占位文本重放；
// contextWindow 为 0 时按历史条数上限截取，与 Prepare 的模型视图选择一致。
func (s *Context) HistoryMessages(contextWindow int) []provider.Message {
	entries := s.visibleHistory(contextWindow == 0)
	messages := make([]provider.Message, 0, len(entries))
	for _, entry := range entries {
		messages = append(messages, agentmemory.ReplayEntry(entry, nil, false)...)
	}
	return messages
}

// PreparePatched 按候选模型的可见历史保留工具身份，替换后的正文只参与本次请求。
func (s *Context) PreparePatched(model *models.Model, request provider.Request, system string) (provider.Request, error) {
	// 1. 隔离已替换的历史和工具活动，防止再次拼接原文。
	candidate := *s
	if s.RetainTools != nil {
		history := s.RetainedHistory(model)
		candidate.RetainTools = func(_ []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			return s.RetainTools(history, definitions, working)
		}
	}
	candidate.History, candidate.Summary = nil, ""
	candidate.Working, candidate.WorkingCount, candidate.WorkingSummary = nil, 0, ""

	// 2. 首次工具调用前的消息作为输入，仅成功时同步本次校准和工具筛选所需的状态。
	end := slices.IndexFunc(request.Messages, func(m provider.Message) bool { return len(m.ToolCalls) > 0 })
	if end < 0 {
		end = len(request.Messages)
	}
	input := request.Messages[:end]
	request.Messages = request.Messages[end:]
	current, err := candidate.Prepare(model, []provider.Message{{Role: provider.RoleSystem, Content: system}}, input, request, false)
	if err != nil {
		return current, err
	}
	s.SkipAutomatic, s.LastRequest, s.DeferredNames = candidate.SkipAutomatic, current, candidate.DeferredNames
	return current, nil
}

// SetInjections 固定本次请求在输入后和工具活动后的注入段落。
func (s *Context) SetInjections(turn, end string) { s.TurnContext, s.RequestEnd = turn, end }

// DeferredTools 返回实际请求允许的延迟工具名，调用方只读。
func (s *Context) DeferredTools() []string { return s.DeferredNames }
