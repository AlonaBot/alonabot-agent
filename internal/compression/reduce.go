package compression

import (
	"fmt"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	compactapi "github.com/AlonaBot/AlonaBot/sdk/agent/hook/compact"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const summaryBudgetParts = 4

// historyTurnEnd 定位下一条用户消息，保持压缩按完整历史轮次进行。
func historyTurnEnd(history []agentmemory.Entry, start int) int {
	end := start + 1
	for end < len(history) && history[end].Role != provider.RoleUser {
		end++
	}
	return end
}

// summaryModel 优先使用配置的摘要模型，未指定时沿用当前实际模型。
func (s *Context) summaryModel(model *models.Model) *models.Model {
	if s.configuredSummaryModel != nil {
		return s.configuredSummaryModel
	}
	return model
}

// reduce 逐步压缩最早历史轮次、工具活动及过长结果，保留当前输入与工具定义。
func (s *Context) reduce(model *models.Model, target, needed int, force bool) (bool, error) {
	// 1. 从最早的完整轮次起移除历史；summary 模式先把移除部分并入历史摘要。
	history := s.visibleHistory(false)
	if len(history) > 0 {
		end, removed := 0, 0
		for end < len(history) && (removed < max(1, needed)+target/summaryBudgetParts || end == 0) {
			next := historyTurnEnd(history, end)
			if force && needed <= 0 && next == len(history) {
				break // /compact 且估算本未超出 target 时，不移除最后一个完整轮次。
			}
			for _, entry := range history[end:next] {
				for _, message := range agentmemory.ReplayEntry(entry, s.images, model.AcceptsImages()) {
					removed += estimateMessage(message)
				}
			}
			end = next
		}
		if end == 0 {
			return false, nil
		}

		input := compactapi.Input{Mode: compactapi.Trim, Focus: s.Focus}
		if s.Policy.Mode == agentconfig.CompressionSummary {
			input.Mode = compactapi.Summary
		}
		for _, entry := range history[:end] {
			for _, message := range agentmemory.ReplayEntry(entry, nil, false) {
				input.Records = append(input.Records, compactapi.Record{Speaker: entry.Speaker, Role: hook.Role(message.Role), Text: message.Content})
			}
		}
		if err := s.Hooks.BeforeCompact(s.ctx, &input); err != nil {
			return false, err
		}
		if s.Policy.Mode == agentconfig.CompressionSummary {
			messages := make([]provider.Message, 0, end)
			for _, entry := range history[:end] {
				for _, message := range agentmemory.ReplayEntry(entry, s.images, s.summaryModel(model).AcceptsImages()) {
					if entry.Speaker != "" {
						message.Content = "[Speaker: " + entry.Speaker + "]\n" + message.Content
					}
					messages = append(messages, message)
				}
			}
			summaryContext := *s
			if input.Focus != "" {
				summaryContext.extraPriorities = append(summaryContext.extraPriorities, "For this manual compaction, preserve: "+input.Focus)
			}
			for _, focus := range input.Contributions {
				summaryContext.extraPriorities = append(summaryContext.extraPriorities, "["+focus.PluginID+"] "+focus.Text)
			}
			summary, err := summaryContext.summarize(s.summaryModel(model), s.Summary, messages, target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.Summary = summary
		}
		s.pending = append(s.pending, compactapi.Outcome{Meta: input.Meta, Trigger: input.Trigger, Mode: input.Mode, Records: input.Records, Summary: s.Summary})
		s.covered = history[end-1].Seq
		return true, nil
	}

	// 2. 出现下一组调用后，移出最早的调用消息（含正文）及紧随的连续工具结果，保留独立的转向和正文消息。
	start := -1
	for i, message := range s.Working {
		if len(message.ToolCalls) == 0 {
			continue
		}
		if start < 0 {
			start = i
			continue
		}

		end := start + 1
		for end < i && len(s.Working[end].ToolResults) > 0 {
			end++
		}
		if s.Policy.Mode == agentconfig.CompressionSummary {
			summary, err := s.summarize(s.summaryModel(model), s.WorkingSummary, s.Working[start:end], target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.WorkingSummary = summary
		}
		s.Working = slices.Delete(s.Working, start, end)
		return true, nil
	}

	// 3. 只剩最新一组工具活动时（仅 summary 模式）：优先摘要第一条超过 target/summaryBudgetParts 的工具结果；
	// 没有这样的结果时才重新压缩历史摘要。每次调用只处理其中一处。
	if s.Policy.Mode == agentconfig.CompressionSummary {
		for i := range s.Working {
			for j, result := range s.Working[i].ToolResults {
				if estimateText(result.Content) <= max(1, target/summaryBudgetParts) {
					continue
				}
				summary, err := s.summarize(s.summaryModel(model), "", []provider.Message{{Role: provider.RoleUser, ToolResults: []provider.ToolResult{result}}}, target/summaryBudgetParts)
				if err != nil {
					return false, err
				}
				s.Working[i].ToolResults[j].Content = "[Tool result summary]\n" + summary
				return true, nil
			}
		}
		if s.Summary != "" {
			summary, err := s.summarize(s.summaryModel(model), s.Summary, nil, target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.Summary = summary
			return true, nil
		}
	}
	return false, nil
}

// fitToolImages 只修改 Build 生成的发送副本，保留 Working 的完整批次供下一次模型尝试。
func (s *Context) fitToolImages(model *models.Model, current provider.Request, budget int) bool {
	working := current.Messages[len(current.Messages)-len(s.Working):]
	for i, batch := range slices.Backward(working) {
		if len(batch.ToolCalls) > 0 {
			break
		}
		if len(batch.ToolResults) == 0 || len(batch.Images) == 0 {
			continue
		}
		if !model.AcceptsImages() {
			working[i].Images = nil
			return s.agent.Estimate(model, current) <= budget
		}
		text := batch.Content
		if text != "" {
			text += "\n"
		}
		for keep := len(batch.Images) - 1; keep >= 0; keep-- {
			working[i].Images = batch.Images[:keep]
			working[i].Content = text + fmt.Sprintf("Sent first %d of %d images in successful view_image order. Remaining images unseen. Request fewer or smaller images.", keep, len(batch.Images))
			if s.agent.Estimate(model, current) <= budget {
				return true
			}
		}
		working[i] = batch
		break
	}
	return false
}
