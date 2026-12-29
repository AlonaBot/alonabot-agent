package compression

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	compactapi "github.com/AlonaBot/AlonaBot/sdk/agent/hook/compact"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

const (
	compressionEntry = "context_compaction"

	estimatedTokenBytes    = 2
	estimatedMessageTokens = 12
	estimatedImageTokens   = 4096
	summaryBudgetParts     = 4
)

// ErrCompression 标识上下文预算或摘要过程失败。
var ErrCompression = errors.New("context compression failed")

// CompactHooks 在摘要前收集重点，在检查点发布后通知观察者。
type CompactHooks interface {
	BeforeCompact(context.Context, *compactapi.Input) error
	AfterCompact(context.Context, compactapi.Outcome)
}

// Context 保存一轮的原始历史与可压缩视图。Prepare 成功时替换视图，失败时沿用上一份视图。
type Context struct {
	Compressing            func(*models.Model, provider.Request, int) // 进入压缩时发布本次请求的原始估算。
	SkipAutomatic          bool                                       // 本轮自动摘要失败后，仅超预算时再次压缩。
	Hooks                  CompactHooks
	TurnContext            string                                                                                             // 本轮输入后的参考资料，不写入历史或工具摘要。
	RequestEnd             string                                                                                             // 每次推理的实时资料与时间，仅在组装请求时追加，避免改写工具历史前缀。
	RetainTools            func([]agentmemory.Entry, []provider.Tool, []provider.Message) ([]provider.Tool, []string, string) // 候选历史缩减时移除失效工作集，保留本轮加载。
	DeferredNames          []string                                                                                           // 最终请求经钩子和历史筛选后允许的延迟工具。
	Focus                  string
	extraPriorities        []string // 手动压缩重点与 BeforeAgentCompact 钩子附加的保留要点，不覆盖基础摘要指令。
	pending                []compactapi.Outcome
	agent                  *Coordinator
	ctx                    context.Context
	db                     *gorm.DB
	session                string
	generation             uint64 // 读取历史时的 reset 代次；发布检查点前与当前代次比对
	Policy                 agentconfig.CompressionPolicy
	configuredSummaryModel *models.Model
	History                []agentmemory.Entry          // 按序号排列的普通历史，不含旧版冻结笔记和压缩检查点；压缩不修改它
	images                 map[uint64]agentmemory.Image // 按图片编号索引的已保存图片；缺失的图片以占位文本重放，nil 表示全部缺失
	covered                uint64                       // 已被检查点覆盖的最后一条历史序号（含）；0 表示没有覆盖
	Summary                string                       // 覆盖范围内历史的滚动摘要；truncate 模式或尚未摘要时为空
	Working                []provider.Message           // 本轮原样发送的转向、回复与工具活动
	WorkingCount           int                          // 调用方 request.Messages 中已并入 working 的条数；prepare 只追加其后的新消息
	WorkingSummary         string                       // 已移出 working 的工具活动摘要；truncate 模式下为空
	warnedCapacity         map[string]bool              // 已警告缺少 context_window 的模型名，每轮每个模型只警告一次
	LastRequest            provider.Request             // 最近一次 Prepare 成功组装的请求，供响应成功后校准估算。
}

// NewCompressionContext 按有效压缩策略区分历史与检查点，跳过旧版冻结笔记，拒绝序号无效的检查点。
func NewCompressionContext(a *Coordinator, ctx context.Context, db *gorm.DB, session string, generation uint64, values config.Config, entries []agentmemory.Entry, images map[uint64]agentmemory.Image) (*Context, error) {
	// 1. 固定本轮策略和摘要模型，未指定时跟随每次实际尝试的模型。
	policy, err := a.Configuration.Compression(values)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCompression, err)
	}
	state := &Context{agent: a, ctx: ctx, db: db, session: session, generation: generation, Policy: policy, images: images, warnedCapacity: make(map[string]bool)}
	if policy.ModelName != "" {
		state.configuredSummaryModel = a.Models.Model(policy.ModelName)
	}

	// 2. 仅恢复与当前压缩模式匹配的检查点。
	for _, entry := range entries {
		switch entry.Category {
		case agentmemory.MemorySnapshot:
			continue
		case compressionEntry:
			if entry.Compression == nil || entry.Compression.ThroughSequence >= entry.Seq {
				return nil, fmt.Errorf("%w: invalid compression checkpoint at sequence %d", ErrCompression, entry.Seq)
			}
			if entry.Compression.Mode == policy.Mode && entry.Compression.ThroughSequence >= state.covered {
				state.covered, state.Summary = entry.Compression.ThroughSequence, entry.Content
			}
		default:
			state.History = append(state.History, entry)
		}
	}
	return state, nil
}

// estimateRequest 累计消息、图片与工具定义的基础 token 估算，模型校准由 Estimate 统一应用。
func estimateRequest(request provider.Request) int {
	total := 0
	for _, entry := range request.Messages {
		total += estimateMessage(entry)
	}

	for _, tool := range request.Tools {
		total += estimatedMessageTokens + estimateText(tool.Name) + estimateText(tool.Description) + estimateText(string(tool.InputSchema))
	}
	return total
}

// estimateText 按固定字节比例向上取整估算文本 token。
func estimateText(text string) int {
	return (len(text) + estimatedTokenBytes - 1) / estimatedTokenBytes
}

// estimateMessage 累计单条消息正文、图片、工具调用及结果的基础开销。
func estimateMessage(entry provider.Message) int {
	total := estimatedMessageTokens + estimateText(entry.Content) + len(entry.Images)*estimatedImageTokens
	for _, call := range entry.ToolCalls {
		total += estimatedMessageTokens + estimateText(call.ID) + estimateText(call.Name) + estimateText(string(call.Arguments)) + estimateText(string(call.Replay))
	}
	for _, result := range entry.ToolResults {
		total += estimatedMessageTokens + estimateText(result.ToolCallID) + estimateText(result.Content)
	}
	return total
}

// Estimate 应用当前模型的 EMA 系数估算输入 token，未校准模型使用系数 1。
func (a *Coordinator) Estimate(model *models.Model, request provider.Request) int {
	multiplier := 1.0
	if stored, ok := a.tokenEstimates.Load(model.Name); ok {
		multiplier = stored.(float64)
	}
	return int(math.Ceil(float64(estimateRequest(request)) * multiplier))
}

// Calibrate 将一次实际输入用量并入有界 EMA，后续正常样本可降低异常高估。
func (a *Coordinator) Calibrate(model *models.Model, request provider.Request, usage *provider.Usage) {
	if usage == nil || usage.InputTokens == nil || *usage.InputTokens <= 0 {
		return
	}
	estimate := estimateRequest(request)
	if estimate == 0 {
		return
	}
	ratio := max(minimumCalibration, min(maximumCalibration, float64(*usage.InputTokens)/float64(estimate)))
	// CAS 使并发轮次的每个观测都进入移动平均。
	for {
		previous, _ := a.tokenEstimates.LoadOrStore(model.Name, float64(1))
		multiplier := previous.(float64)*(1-calibrationWeight) + ratio*calibrationWeight
		if a.tokenEstimates.CompareAndSwap(model.Name, previous, multiplier) {
			return
		}
	}
}

const (
	minimumCalibration = 0.5
	maximumCalibration = 4.0
	calibrationWeight  = 0.2
)

// percentOf 计算整数百分比，先拆分商和余数以保持计算范围。
func percentOf(value, percent int) int {
	return value/agentconfig.PercentWhole*percent + value%agentconfig.PercentWhole*percent/agentconfig.PercentWhole
}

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
		if s.Policy.Mode == "" {
			count = s.agent.Configuration.HistoryEntries
		}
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

// Prepare 在副本上裁剪或摘要上下文。失败时已记录的摘要用量、校准结果及已追加的检查点仍然生效。
func (s *Context) Prepare(model *models.Model, prefix, suffix []provider.Message, request provider.Request, force bool) (provider.Request, error) {
	// 1. 在候选副本上并入本轮新增的工具循环消息。未配置 context_window 时按条数截取历史，强制压缩则报错。
	// 未强制压缩且估算未达阈值时直接返回组装好的请求。
	candidate := *s
	candidate.Working = append(CloneMessages(s.Working), CloneMessages(request.Messages[s.WorkingCount:])...)
	candidate.WorkingCount = len(request.Messages)
	if model.ContextWindow == 0 {
		if force {
			return provider.Request{}, fmt.Errorf("%w: configure context_window for model %s", ErrCompression, model.Name)
		}
		if !s.warnedCapacity[model.Name] {
			slog.Warn(fmt.Sprintf("Agent model %s has no context window configured; conversation history uses the entry limit", model.Name), "model", model.Name)
			s.warnedCapacity[model.Name] = true
		}
		candidate.Working, candidate.WorkingSummary = CloneMessages(request.Messages), ""
		current := candidate.Build(model, prefix, suffix, request, true)
		candidate.LastRequest = current
		*s = candidate
		return current, nil
	}

	budget := model.ContextWindow - request.MaxTokens
	current := candidate.Build(model, prefix, suffix, request, false)
	before := s.agent.Estimate(model, current)

	if !force && (before < percentOf(budget, s.Policy.Threshold) || candidate.SkipAutomatic && before <= budget) {
		candidate.LastRequest = current
		*s = candidate
		return current, nil
	}

	// 2. 暂时排除历史、摘要和工具活动，估算系统指令、工具和本轮输入的固定开销。固定开销占满输入预算时报错。
	fixedView := candidate
	fixedView.History, fixedView.Working = nil, nil
	fixedView.Summary, fixedView.WorkingSummary = "", ""
	fixed := fixedView.Build(model, prefix, suffix, request, false)
	fixedTokens := s.agent.Estimate(model, fixed)
	if fixedTokens >= budget {
		return provider.Request{}, fmt.Errorf("%w: model %s input budget %d is exhausted by system instructions, tools and current input (estimated %d tokens)", ErrCompression, model.Name, budget, fixedTokens)
	}

	// 3. 以预算的一半为目标，固定开销达到一半时改取它与预算的中点。无可压缩内容时允许高于目标，但仍超预算则报错。
	target := percentOf(budget, agentconfig.CompressionTargetPercent)
	if fixedTokens >= target {
		target = fixedTokens + (budget-fixedTokens)/2
	}
	if s.Compressing != nil {
		s.Compressing(model, current, before)
	}
	manual := force
	compressed := false
	for force || s.agent.Estimate(model, current) > target {
		if err := s.ctx.Err(); err != nil {
			return provider.Request{}, err
		}
		// 工具摘要会原地改写结果，只有确实缩短的步骤才能替换候选视图。
		next := candidate
		next.Working = CloneMessages(candidate.Working)
		estimated := s.agent.Estimate(model, current)
		changed, err := next.reduce(model, target, estimated-target, force)
		if cancelled := s.ctx.Err(); cancelled != nil {
			return provider.Request{}, cancelled
		}
		force = false
		if err == nil && !changed {
			if estimated > budget && !candidate.fitToolImages(model, current, budget) {
				return provider.Request{}, fmt.Errorf("%w: model %s context still exceeds input budget %d after processing (estimated %d tokens)", ErrCompression, model.Name, budget, estimated)
			}
			break
		}
		var reduced provider.Request
		if err == nil {
			reduced = next.Build(model, prefix, suffix, request, false)
			if estimateRequest(reduced) >= estimateRequest(current) {
				if s.agent.Estimate(model, current) > budget && candidate.fitToolImages(model, current, budget) {
					break
				}
				err = fmt.Errorf("%w: model %s summary did not reduce context size", errSummary, model.Name)
			}
		}
		if err != nil {
			// 摘要模型可能与对话模型相同，按最新校准复核上一步请求。
			if manual || !errors.Is(err, errSummary) || s.agent.Estimate(model, current) > budget {
				return provider.Request{}, fmt.Errorf("%w: %w", ErrCompression, err)
			}
			slog.Warn("Agent continued with the last usable context after automatic compression failed", "model", model.Name, "error", s.agent.Models.Sanitize(err.Error()))
			candidate.SkipAutomatic = true
			break
		}
		candidate, current = next, reduced
		compressed = true
	}

	// 4. 覆盖范围或摘要变化时尝试追加检查点，追加和图片清理成功后通知 AfterCompact。跳过追加时仍替换视图并按压缩情况记录日志。
	if candidate.covered != s.covered || candidate.Summary != s.Summary {
		published, err := candidate.publish()
		if err != nil {
			return provider.Request{}, fmt.Errorf("%w: %w", ErrCompression, err)
		}
		if published {
			// 清理缓存后刷新历史图片，保留本次请求已经选好的工具图。
			working := current.Messages[len(current.Messages)-len(candidate.Working):]
			current = candidate.Build(model, prefix, suffix, request, false)
			copy(current.Messages[len(current.Messages)-len(working):], working)
			for _, outcome := range candidate.pending {
				candidate.Hooks.AfterCompact(s.ctx, outcome)
			}
		}
		candidate.pending = nil
	}
	candidate.LastRequest = current
	*s = candidate
	if compressed {
		slog.Info(fmt.Sprintf("Agent compressed conversation using %s: estimated input changed from %d to %d tokens", s.Policy.Mode, before, s.agent.Estimate(model, current)),
			"mode", s.Policy.Mode, "model", model.Name, "input_tokens_before", before, "input_tokens_after", s.agent.Estimate(model, current))
	}
	return current, nil
}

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
			working[i].Content = text + fmt.Sprintf("Sent first %d of %d images in successful ViewImage order. Remaining images unseen. Request fewer or smaller images.", keep, len(batch.Images))
			if s.agent.Estimate(model, current) <= budget {
				return true
			}
		}
		working[i] = batch
		break
	}
	return false
}

// publish 持会话锁核对重置代次，返回是否已追加检查点。已有同模式检查点覆盖更远时跳过追加，追加后图片清理失败则返回 true 和错误。
func (s *Context) publish() (bool, error) {
	lock := s.agent.Memory.SessionLock(s.session)
	lock.Lock()
	defer lock.Unlock()
	settings, err := s.agent.Memory.Settings(s.ctx, s.session, s.db)
	if err != nil {
		return false, err
	}

	if settings.ResetGeneration != s.generation {
		return false, agentmemory.ErrConversationReset
	}

	entries, err := agentmemory.ReadConversation(s.ctx, s.session)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 || entries[len(entries)-1].Seq < s.covered {
		return false, errors.New("conversation history was cleared during compression")
	}
	for _, entry := range entries {
		if entry.Category == compressionEntry && entry.Compression != nil && entry.Compression.Mode == s.Policy.Mode && entry.Compression.ThroughSequence > s.covered {
			return false, nil // 更晚的轮次已发布覆盖范围更大的检查点。
		}
	}

	entry, err := json.Marshal(agentmemory.Entry{Role: provider.RoleUser, Category: compressionEntry, Content: s.Summary, Compression: &agentmemory.Checkpoint{Mode: s.Policy.Mode, ThroughSequence: s.covered}})
	if err != nil {
		return false, fmt.Errorf("encode compression checkpoint: %w", err)
	}
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	if _, err := conversation.Append(s.ctx, s.session, entry); err != nil {
		return false, fmt.Errorf("append compression checkpoint: %w", err)
	}
	return true, agentmemory.CompactImages(s.ctx, s.db, s.session, settings.ImageCount, s.covered, s.images)
}

// Coordinator 拥有每个模型的 EMA 校准状态，借用配置和会话存储完成预算管理。
type Coordinator struct {
	Configuration  *agentconfig.Configuration
	Models         *models.Registry
	Memory         *agentmemory.Store
	tokenEstimates sync.Map
}

// Reset 清空启动代次的运行快照，调用方在组件启动阶段执行。
func (a *Coordinator) Reset() { a.tokenEstimates.Clear() }
