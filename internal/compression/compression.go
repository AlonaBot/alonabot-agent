package compression

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	compactapi "github.com/AlonaBot/AlonaBot/sdk/agent/hook/compact"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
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
		case agentmemory.CheckpointCategory:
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

// percentOf 计算整数百分比，先拆分商和余数以保持计算范围。
func percentOf(value, percent int) int {
	return value/agentconfig.PercentWhole*percent + value%agentconfig.PercentWhole*percent/agentconfig.PercentWhole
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
		checkpoint := agentmemory.Checkpoint{Mode: candidate.Policy.Mode, ThroughSequence: candidate.covered}
		published, err := s.agent.Memory.PublishCheckpoint(s.ctx, s.db, s.session, s.generation, checkpoint, candidate.Summary, s.images)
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
		after := s.agent.Estimate(model, current)
		slog.Info(fmt.Sprintf("Agent compressed conversation using %s: estimated input changed from %d to %d tokens", s.Policy.Mode, before, after),
			"mode", s.Policy.Mode, "model", model.Name, "input_tokens_before", before, "input_tokens_after", after)
	}
	return current, nil
}
