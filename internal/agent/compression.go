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

type compressionPolicy struct {
	mode      string
	model     *configuredModel
	threshold int
	prompt    string
}

type compressionCheckpoint struct {
	Mode            string `json:"mode"`
	ThroughSequence uint64 `json:"through_sequence"`
}

// compressionContext 持有一轮内的原始历史与模型视图。历史检查点只覆盖 Core 序号，
// 工具视图只在本轮复用；摘要成功且 reset 代次仍有效时才发布持久检查点。
type compressionContext struct {
	agent          *component
	ctx            context.Context
	db             *gorm.DB
	session        string
	generation     uint64
	policy         compressionPolicy
	history        []conversationEntry
	snapshot       *conversationEntry
	images         map[uint64]conversationImage
	covered        uint64
	summary        string
	working        []provider.Message
	workingCount   int
	workingSummary string
	warnedCapacity map[string]bool
	lastRequest    provider.Request
}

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

func newCompressionContext(a *component, ctx context.Context, db *gorm.DB, session string, generation uint64, values config.Values, entries []conversationEntry, images map[uint64]conversationImage) (*compressionContext, error) {
	policy, err := a.config.compression(values)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCompression, err)
	}
	state := &compressionContext{agent: a, ctx: ctx, db: db, session: session, generation: generation, policy: policy, images: images, warnedCapacity: make(map[string]bool)}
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

func estimateText(text string) int {
	return (len(text) + estimatedTokenBytes - 1) / estimatedTokenBytes
}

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

func (a *component) estimate(model *configuredModel, request provider.Request) int {
	multiplier := 1.0
	if stored, ok := a.tokenEstimates.Load(model.name); ok {
		multiplier = stored.(float64)
	}
	return int(math.Ceil(float64(estimateRequest(request)) * multiplier))
}

func (a *component) calibrate(model *configuredModel, request provider.Request, usage *provider.Usage) {
	if usage != nil && usage.InputTokens > 0 {
		// 基础估算保留余量，实际用量更高时修正整个请求的开销。
		ratio := math.Max(1, float64(usage.InputTokens)/float64(estimateRequest(request)))
		for {
			previous, loaded := a.tokenEstimates.LoadOrStore(model.name, ratio)
			if !loaded || previous.(float64) >= ratio || a.tokenEstimates.CompareAndSwap(model.name, previous, ratio) {
				break
			}
		}
	}
}

func percentOf(value, percent int) int {
	return value/percentWhole*percent + value%percentWhole*percent/percentWhole
}

func cloneMessages(messages []provider.Message) []provider.Message {
	cloned := slices.Clone(messages)
	for i := range cloned {
		cloned[i].ToolResults = slices.Clone(cloned[i].ToolResults)
	}
	return cloned
}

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

func (s *compressionContext) build(model *configuredModel, prefix, suffix []provider.Message, request provider.Request, legacy bool) provider.Request {
	messages := slices.Clone(prefix)
	if s.snapshot != nil {
		messages = append(messages, provider.Message{Role: roleSystem, Content: s.snapshot.Content})
	}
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

func (s *compressionContext) prepare(model *configuredModel, prefix, suffix []provider.Message, request provider.Request, force bool) (provider.Request, error) {
	// 1. 候选视图独立持有工具结果；失败时原始结果和上一份有效视图保持不变。
	candidate := *s
	candidate.working = append(cloneMessages(s.working), cloneMessages(request.Messages[s.workingCount:])...)
	candidate.workingCount = len(request.Messages)
	if model.contextWindow == 0 {
		if force {
			return provider.Request{}, fmt.Errorf("%w: configure context_window for model %s", errCompression, model.name)
		}
		if !s.warnedCapacity[model.name] {
			slog.WarnContext(s.ctx, fmt.Sprintf("Agent model %s has no context window configured; conversation history uses the entry limit", model.name), "model", model.name)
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
	// 2. 固定提示和本轮用户输入原样保留，容量压力只处理历史和已完成的工具活动。
	fixed := request
	fixed.Messages = append(slices.Clone(prefix), suffix...)
	if s.snapshot != nil {
		fixed.Messages = append(fixed.Messages, provider.Message{Role: roleSystem, Content: s.snapshot.Content})
	}
	fixedTokens := s.agent.estimate(model, fixed)
	if fixedTokens >= budget {
		return provider.Request{}, fmt.Errorf("%w: model %s input budget %d is exhausted by system instructions, tools and current input (estimated %d tokens)", errCompression, model.name, budget, fixedTokens)
	}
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
	// 3. 检查点独立追加，不改变正文与图片保存时的条目位置。
	if candidate.covered != s.covered || candidate.summary != s.summary {
		if err := candidate.publish(); err != nil {
			return provider.Request{}, fmt.Errorf("%w: %w", errCompression, err)
		}
	}
	candidate.lastRequest = current
	*s = candidate
	if compressed {
		slog.InfoContext(s.ctx, fmt.Sprintf("Agent compressed conversation using %s: estimated input changed from %d to %d tokens", s.policy.mode, before, s.agent.estimate(model, current)),
			"mode", s.policy.mode, "model", model.name, "input_tokens_before", before, "input_tokens_after", s.agent.estimate(model, current))
	}
	return current, nil
}

func historyTurnEnd(history []conversationEntry, start int) int {
	end := start + 1
	for end < len(history) && history[end].Role != roleUser {
		end++
	}
	return end
}

func (s *compressionContext) summaryModel(model *configuredModel) *configuredModel {
	if s.policy.model != nil {
		return s.policy.model
	}
	return model
}

func (s *compressionContext) reduce(model *configuredModel, target, needed int, force bool) (bool, error) {
	history := s.visibleHistory(false)
	if len(history) > 0 {
		end, removed := 0, 0
		for end < len(history) && (removed < max(1, needed)+target/summaryBudgetParts || end == 0) {
			next := historyTurnEnd(history, end)
			if force && needed <= 0 && next == len(history) {
				break // 手动处理小上下文时保留最新完整轮次。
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
	// 工具循环一次追加 assistant 调用和 user 结果，按整组处理，保留最新一组。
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
