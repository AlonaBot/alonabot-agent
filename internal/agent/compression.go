package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/alonabot-agent/provider"
	"gorm.io/gorm"
)

const (
	compressionTruncate      = "truncate"
	compressionSummary       = "summary"
	compressionEntry         = "context_compaction"
	compressionTargetPercent = 50
	percentWhole             = 100
	estimatedTokenBytes      = 2
	estimatedMessageTokens   = 12
	estimatedImageTokens     = 4096
	summaryBudgetParts       = 4
)

var errCompression = errors.New("context compression failed")

// compressionPolicy 描述一轮请求采用的上下文压缩策略，由 (*configuration).compression 从 Profile 配置解析并校验。
type compressionPolicy struct {
	mode      string           // compressionTruncate 或 compressionSummary
	model     *configuredModel // 生成摘要的 chat 模型；nil 表示沿用本次实际请求的模型（含回退模型）
	threshold int              // 估算输入达到输入预算的该百分比时触发压缩，取值 51～99
	prompt    string           // 追加在默认摘要指令后的保留重点；/compact 的 focus 也追加在这里
}

// compressionCheckpoint 标记会话中 ThroughSequence 及之前的历史已被压缩：同 Mode 下这些条目不再发送，
// summary 模式由检查点条目的 Content 摘要代替。检查点作为独立条目追加，ThroughSequence 必须小于检查点自身的序号。
type compressionCheckpoint struct {
	Mode            string `json:"mode"`             // 产生检查点的压缩模式；只有与当前策略相同的检查点生效
	ThroughSequence uint64 `json:"through_sequence"` // 被覆盖的最后一条 Core 会话序号（含）
}

// compressionContext 持有一轮内的原始历史与模型视图。历史检查点只覆盖 Core 序号，
// 工具视图只在本轮复用。压缩改变了覆盖范围或历史摘要时（truncate 模式只改覆盖范围），由 publish 在 reset 代次未变、
// 且没有更晚的同模式检查点时追加持久检查点。
//
// build 按以下顺序组装模型请求：固定前缀（system 区）、历史摘要、未被检查点覆盖的历史、
// 本轮输入（suffix）、工具活动摘要、仍原样保留的工具循环消息。prepare 在副本上估算并压缩，
// 成功后整体替换自身，失败时保留上一份有效视图。压缩按 reduce 的顺序逐步进行：先移除或摘要最早的
// 完整历史轮次，历史用尽后再移除或摘要最早的工具调用组，最后摘要单条过大的工具结果和历史摘要。
// 模型未配置 context_window 时只按 history_entries 截取历史，不使用检查点和摘要。
type compressionContext struct {
	agent          *component
	ctx            context.Context
	logger         *slog.Logger // logger 将压缩日志关联到发起调用。
	db             *gorm.DB
	session        string
	generation     uint64 // 读取历史时的 reset 代次；发布检查点前与当前代次比对
	policy         compressionPolicy
	history        []conversationEntry          // 按序号排列的普通历史，不含记忆快照和压缩检查点；压缩不修改它
	snapshot       *conversationEntry           // 历史首条冻结的记忆快照；由调用方作为 memory 段放入 system 区，不随历史发送。nil 表示没有快照。
	images         map[uint64]conversationImage // 按图片编号索引的已保存图片；缺失的图片以占位文本重放，nil 表示全部缺失
	covered        uint64                       // 已被检查点覆盖的最后一条历史序号（含）；0 表示没有覆盖
	summary        string                       // 覆盖范围内历史的滚动摘要；truncate 模式或尚未摘要时为空
	working        []provider.Message           // 本轮工具循环中仍原样发送的消息，assistant 调用与 user 结果成对出现
	workingCount   int                          // 调用方 request.Messages 中已并入 working 的条数；prepare 只追加其后的新消息
	workingSummary string                       // 已移出 working 的工具活动摘要；truncate 模式下为空
	warnedCapacity map[string]bool              // 已警告缺少 context_window 的模型名，每轮每个模型只警告一次
	lastRequest    provider.Request             // 最近一次 prepare 实际发送的请求；成功响应后据此校准估算
}

// compression 读取 Profile 的压缩配置并校验模式、阈值范围和 compression_model；错误以配置路径开头。
func (s *configuration) compression(values config.Values) (compressionPolicy, error) {
	policy := compressionPolicy{mode: values.String("compression_mode"), threshold: int(values.Int("compression_threshold")), prompt: values.String("compression_prompt")}
	if policy.mode != compressionTruncate && policy.mode != compressionSummary {
		return policy, fmt.Errorf("$.compression_mode: must be truncate or summary")
	}
	if policy.threshold <= compressionTargetPercent || policy.threshold >= percentWhole {
		return policy, fmt.Errorf("$.compression_threshold: must be between %d and %d", compressionTargetPercent+1, percentWhole-1)
	}
	if name := values.String("compression_model"); name != "" {
		policy.model = s.model(name)
		if policy.model == nil || policy.model.modelType != modelChat {
			return policy, fmt.Errorf("$.compression_model: must name a configured chat model")
		}
	}
	return policy, nil
}

// newCompressionContext 把 entries 分为普通历史、记忆快照和压缩检查点：memory_enabled 关闭时忽略快照，
// 检查点取与当前模式相同且覆盖范围最大的一份。entries 须按序号排列；检查点格式无效时返回 errCompression。
func newCompressionContext(a *component, ctx context.Context, logger *slog.Logger, db *gorm.DB, session string, generation uint64, values config.Values, entries []conversationEntry, images map[uint64]conversationImage) (*compressionContext, error) {
	policy, err := a.config.compression(values)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCompression, err)
	}
	state := &compressionContext{agent: a, ctx: ctx, logger: logger, db: db, session: session, generation: generation, policy: policy, images: images, warnedCapacity: make(map[string]bool)}
	for _, entry := range entries {
		switch entry.Kind {
		case memorySnapshot:
			if values.Bool("memory_enabled") {
				state.snapshot = new(entry)
			}
		case compressionEntry:
			if entry.Compression == nil || entry.Compression.ThroughSequence >= entry.seq {
				return nil, fmt.Errorf("%w: invalid compression checkpoint at sequence %d", errCompression, entry.seq)
			}
			if entry.Compression.Mode == policy.mode && entry.Compression.ThroughSequence >= state.covered {
				state.covered, state.summary = entry.Compression.ThroughSequence, entry.Content
			}
		default:
			state.history = append(state.history, entry)
		}
	}
	return state, nil
}

// estimateRequest 不调用模型粗略估算请求的输入 token：文本按每 estimatedTokenBytes 字节一个 token，
// 每条消息、工具调用、工具结果和工具定义另加固定开销，每张图片按 estimatedImageTokens 计。
// 结果未按模型校准，比较预算时用 (*component).estimate。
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

// estimateText 按字节数向上取整估算 token；对多数文本偏高，为未校准的估算留出余量。
func estimateText(text string) int {
	return (len(text) + estimatedTokenBytes - 1) / estimatedTokenBytes
}

// estimateMessage 估算单条消息的 token 数：固定开销加正文、图片、工具调用与工具结果的估算。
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

// estimate 返回乘以模型校准系数后的估算值；该模型尚无实际用量时系数为 1。
func (a *component) estimate(model *configuredModel, request provider.Request) int {
	multiplier := 1.0
	if stored, ok := a.tokenEstimates.Load(model.name); ok {
		multiplier = stored.(float64)
	}
	return int(math.Ceil(float64(estimateRequest(request)) * multiplier))
}

// calibrate 用一次成功请求的实际输入用量更新模型的校准系数。系数只增不减且不小于 1，
// 配置重新加载时清空；usage 缺失或输入为 0 时不修改。
func (a *component) calibrate(model *configuredModel, request provider.Request, usage *provider.Usage) {
	if usage != nil && usage.InputTokens > 0 {
		// 基础估算保留余量，实际用量更高时修正整个请求的开销。
		ratio := math.Max(1, float64(usage.InputTokens)/float64(estimateRequest(request)))
		for { // 并发轮次可能同时校准同一模型，CompareAndSwap 失败时重读，只保留最大值
			previous, loaded := a.tokenEstimates.LoadOrStore(model.name, ratio)
			if !loaded || previous.(float64) >= ratio || a.tokenEstimates.CompareAndSwap(model.name, previous, ratio) {
				break
			}
		}
	}
}

// percentOf 返回 value 的 percent% 并向下取整；先除后乘，value 很大时乘法也不会溢出。
func percentOf(value, percent int) int {
	return value/percentWhole*percent + value%percentWhole*percent/percentWhole
}

// cloneMessages 复制消息切片和每条消息的 ToolResults，摘要改写工具结果时不影响调用方；其余嵌套切片仍共享。
func cloneMessages(messages []provider.Message) []provider.Message {
	cloned := slices.Clone(messages)
	for i := range cloned {
		cloned[i].ToolResults = slices.Clone(cloned[i].ToolResults)
	}
	return cloned
}

// visibleHistory 返回本次请求要重放的历史；legacy 表示模型未配置 context_window，此时不看检查点。
// 非 legacy 时跳过已被检查点覆盖的条目；truncate 模式或 legacy 时
// 再只保留最后 history_entries 条，非 legacy 下起点后移到 user 条目，保证从完整轮次开始。
func (s *compressionContext) visibleHistory(legacy bool) []conversationEntry {
	history := s.history
	if !legacy {
		start := 0
		for start < len(history) && history[start].seq <= s.covered {
			start++
		}
		history = history[start:]
	}

	if legacy || s.policy.mode == compressionTruncate {
		count := s.agent.config.historyEntries
		if len(history) > count {
			start := len(history) - count
			if !legacy {
				for start < len(history) && history[start].Role != roleUser {
					start++
				}
			}
			history = history[start:]
		}
	}

	return history
}

// build 按类型注释中的顺序组装消息并替换 request.Messages，其他字段原样保留；legacy（模型未配置 context_window）时不放历史摘要。
func (s *compressionContext) build(model *configuredModel, prefix, suffix []provider.Message, request provider.Request, legacy bool) provider.Request {
	messages := slices.Clone(prefix)
	if !legacy && s.summary != "" {
		messages = append(messages, provider.Message{Role: roleUser, Content: "[Earlier conversation summary]\n" + s.summary})
	}
	for _, entry := range s.visibleHistory(legacy) {
		messages = append(messages, replayImages(entry, s.images, model.imageInput))
	}
	messages = append(messages, suffix...)
	if s.workingSummary != "" {
		messages = append(messages, provider.Message{Role: roleUser, Content: "[Earlier tool activity]\n" + s.workingSummary})
	}
	request.Messages = append(messages, s.working...)

	return request
}

// prepare 把本轮工具循环的新消息并入视图，估算超过阈值时压缩，返回实际发送的请求。request.Messages 是
// 调用方累积的工具循环消息；force（/compact）时即使未达阈值也至少压缩一次。成功时更新 s 和 lastRequest，
// 失败时 s 保持不变；错误都包装 errCompression。
func (s *compressionContext) prepare(model *configuredModel, prefix, suffix []provider.Message, request provider.Request, force bool) (provider.Request, error) {
	// 1. 在候选副本上并入本轮新的工具循环消息，失败时 s 不变。模型未配置 context_window 时按条数截取历史（force 报错）；
	// 估算未达阈值且非 force 时直接返回，都不压缩。
	candidate := *s
	candidate.working = append(cloneMessages(s.working), cloneMessages(request.Messages[s.workingCount:])...)
	candidate.workingCount = len(request.Messages)
	if model.contextWindow == 0 {
		if force {
			return provider.Request{}, fmt.Errorf("%w: configure context_window for model %s", errCompression, model.name)
		}
		if !s.warnedCapacity[model.name] {
			s.logger.Warn(fmt.Sprintf("Agent model %s has no context window configured; conversation history uses the entry limit", model.name), "model", model.name)
			s.warnedCapacity[model.name] = true
		}
		candidate.working, candidate.workingSummary = cloneMessages(request.Messages), ""
		current := candidate.build(model, prefix, suffix, request, true)
		candidate.lastRequest = current
		*s = candidate
		return current, nil
	}

	budget := model.contextWindow - request.MaxTokens
	current := candidate.build(model, prefix, suffix, request, false)
	before := s.agent.estimate(model, current)

	if !force && before < percentOf(budget, s.policy.threshold) {
		candidate.lastRequest = current
		*s = candidate
		return current, nil
	}

	// 2. system 区、工具定义和本轮输入原样保留，只压缩历史和已完成的工具活动；固定部分已占满输入预算时报错。
	fixed := request
	fixed.Messages = append(slices.Clone(prefix), suffix...)
	fixedTokens := s.agent.estimate(model, fixed)
	if fixedTokens >= budget {
		return provider.Request{}, fmt.Errorf("%w: model %s input budget %d is exhausted by system instructions, tools and current input (estimated %d tokens)", errCompression, model.name, budget, fixedTokens)
	}

	// 3. 目标为预算的一半，固定部分已超过一半时取固定部分与预算的中点；循环调用 reduce 直到估算不超过目标。
	target := percentOf(budget, compressionTargetPercent)
	if fixedTokens >= target {
		target = fixedTokens + (budget-fixedTokens)/2
	}
	compressed := false
	for force || s.agent.estimate(model, current) > target {
		previous := estimateRequest(current)
		estimated := s.agent.estimate(model, current)
		changed, err := candidate.reduce(model, target, estimated-target, force)
		if err != nil {
			return provider.Request{}, fmt.Errorf("%w: %w", errCompression, err)
		}
		force = false
		if !changed {
			if estimated > budget {
				return provider.Request{}, fmt.Errorf("%w: model %s context still exceeds input budget %d after processing (estimated %d tokens)", errCompression, model.name, budget, estimated)
			}
			break
		}
		current = candidate.build(model, prefix, suffix, request, false)
		if estimateRequest(current) >= previous {
			return provider.Request{}, fmt.Errorf("%w: model %s summary did not reduce context size", errCompression, model.name)
		}
		compressed = true
	}

	// 4. 覆盖范围或摘要有变化时追加检查点条目（不改动已有条目的位置），再替换 s 并记录压缩结果。
	if candidate.covered != s.covered || candidate.summary != s.summary {
		if err := candidate.publish(); err != nil {
			return provider.Request{}, fmt.Errorf("%w: %w", errCompression, err)
		}
	}
	candidate.lastRequest = current
	*s = candidate
	if compressed {
		s.logger.Info(fmt.Sprintf("Agent compressed conversation using %s: estimated input changed from %d to %d tokens", s.policy.mode, before, s.agent.estimate(model, current)),
			"mode", s.policy.mode, "model", model.name, "input_tokens_before", before, "input_tokens_after", s.agent.estimate(model, current))
	}
	return current, nil
}

// historyTurnEnd 返回从 start 开始的轮次的结束下标：下一条 user 条目的位置，或 len(history)。
func historyTurnEnd(history []conversationEntry, start int) int {
	end := start + 1
	for end < len(history) && history[end].Role != roleUser {
		end++
	}
	return end
}

// summaryModel 返回生成摘要的模型：配置了 compression_model 时用它，否则用本次实际发出请求的 model。
func (s *compressionContext) summaryModel(model *configuredModel) *configuredModel {
	if s.policy.model != nil {
		return s.policy.model
	}
	return model
}

// reduce 对 s 做一步压缩，返回是否有变化；没有可压缩的内容时返回 false。needed 是当前估算超出 target 的量，
// 每次至少移除 needed 加 target/summaryBudgetParts 的历史，摘要输出预算为 target/summaryBudgetParts。
func (s *compressionContext) reduce(model *configuredModel, target, needed int, force bool) (bool, error) {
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
				removed += estimateMessage(replayImages(entry, s.images, model.imageInput))
			}
			end = next
		}
		if end == 0 {
			return false, nil
		}

		if s.policy.mode == compressionSummary {
			messages := make([]provider.Message, 0, end)
			for _, entry := range history[:end] {
				message := replayImages(entry, s.images, s.summaryModel(model).imageInput)
				if entry.Speaker != "" {
					message.Content = "[Speaker: " + entry.Speaker + "]\n" + message.Content
				}
				messages = append(messages, message)
			}
			summary, err := s.summarize(s.summaryModel(model), s.summary, messages, target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.summary = summary
		}
		s.covered = history[end-1].seq
		return true, nil
	}

	// 2. 历史用尽后处理工具活动。工具循环一次追加 assistant 调用和 user 结果，按整组处理，保留最新一组。
	if len(s.working) > 2 {
		if s.policy.mode == compressionSummary {
			summary, err := s.summarize(s.summaryModel(model), s.workingSummary, s.working[:2], target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.workingSummary = summary
		}
		s.working = s.working[2:]
		return true, nil
	}

	// 3. 只剩最新一组工具活动时（仅 summary 模式）：优先摘要第一条超过 target/summaryBudgetParts 的工具结果；
	// 没有这样的结果时才重新压缩历史摘要。每次调用只处理其中一处。
	if s.policy.mode == compressionSummary {
		for i := range s.working {
			for j, result := range s.working[i].ToolResults {
				if estimateText(result.Content) <= max(1, target/summaryBudgetParts) {
					continue
				}
				summary, err := s.summarize(s.summaryModel(model), "", []provider.Message{{Role: roleUser, ToolResults: []provider.ToolResult{result}}}, target/summaryBudgetParts)
				if err != nil {
					return false, err
				}
				s.working[i].ToolResults[j].Content = "[Tool result summary]\n" + summary
				return true, nil
			}
		}
		if s.summary != "" {
			summary, err := s.summarize(s.summaryModel(model), s.summary, nil, target/summaryBudgetParts)
			if err != nil {
				return false, err
			}
			s.summary = summary
			return true, nil
		}
	}
	return false, nil
}

// publish 在会话锁内把 covered 和 summary 追加为检查点条目。会话在压缩期间被 reset 或历史被清空时返回错误；
// 已有同模式且覆盖更多的检查点时不追加，返回 nil。
func (s *compressionContext) publish() error {
	lock := s.agent.sessionLock(s.session)
	lock.Lock()
	defer lock.Unlock()
	settings, err := s.agent.settings(s.ctx, s.session, s.db)
	if err != nil {
		return err
	}

	if settings.ResetGeneration != s.generation {
		return errors.New("conversation was reset during compression")
	}

	entries, err := readConversation(s.ctx, s.session)
	if err != nil {
		return err
	}
	if len(entries) == 0 || entries[len(entries)-1].seq < s.covered {
		return errors.New("conversation history was cleared during compression")
	}
	for _, entry := range entries {
		if entry.Kind == compressionEntry && entry.Compression != nil && entry.Compression.Mode == s.policy.mode && entry.Compression.ThroughSequence > s.covered {
			return nil // 更晚的轮次已发布覆盖范围更大的检查点。
		}
	}

	entry, err := json.Marshal(conversationEntry{Role: roleUser, Kind: compressionEntry, Content: s.summary, Compression: &compressionCheckpoint{Mode: s.policy.mode, ThroughSequence: s.covered}})
	if err != nil {
		return fmt.Errorf("encode compression checkpoint: %w", err)
	}
	if _, err := conversation.Append(s.ctx, s.session, entry); err != nil {
		return fmt.Errorf("append compression checkpoint: %w", err)
	}
	return nil
}
