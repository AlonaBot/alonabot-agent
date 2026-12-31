package models

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// ErrUnsupportedInput 表示当前候选无法编码输入，可尝试下一个候选。
var ErrUnsupportedInput = errcode.FailedPrecondition.New("unsupported model input")

const (
	providerRetryInterval = time.Second
	unsupportedModality   = "unsupported_modality"
)

// ConversationStream 通过回调交付正文和工具调用，返回最后尝试的模型名、结果及错误。失败时可能保留部分用量，未尝试时返回所选模型名。
type ConversationStream func(provider.Request, func(provider.Event) error) (string, provider.Result, error)

// modelAttempt 记录一次失败尝试的模型、密钥序号、尝试序号和失败报告。
type modelAttempt struct {
	model    string
	key      int
	attempts int64
	report   provider.ErrorReport
}

// attemptFailure 保留回退链中每个模型的失败记录。
type attemptFailure struct {
	attempts    []modelAttempt
	interrupted bool  // 失败前已向外层交付过文本、媒体或工具调用，不能再重试或回退。
	cause       error // 最后一次失败的原始错误。
}

// Error 按调用顺序返回脱敏诊断，原始错误仍可展开。
func (e *attemptFailure) Error() string {
	var lines []string
	for _, a := range e.attempts {
		detail := string(a.report.Category)
		if a.report.StatusCode != 0 {
			detail += fmt.Sprintf(" (HTTP %d)", a.report.StatusCode)
		}
		if a.report.Summary != "" {
			detail += ": " + a.report.Summary
		}
		lines = append(lines, fmt.Sprintf("%s key %d attempt %d: %s", a.model, a.key, a.attempts, detail))
	}
	return strings.Join(lines, "; ")
}

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *attemptFailure) Unwrap() error { return e.cause }

// AttemptedModel 判断错误链是否含模型尝试失败记录。请求校验失败也可留下记录，取消时可能直接返回原错。
func AttemptedModel(err error) bool {
	var failure *attemptFailure
	return errors.As(err, &failure)
}

// chatCandidates 按配置顺序去重，接纳附件和发送请求共用候选范围。
func (s *Registry) chatCandidates(selected *Model, fallback bool) []*Model {
	models := []*Model{selected}
	seen := map[string]bool{selected.Name: true}
	for _, name := range s.fallbackChatModels {
		if fallback && !seen[name] {
			models = append(models, s.Model(name))
			seen[name] = true
		}
	}
	return models
}

// RetryStream 固定去重的回退链，按配置尝试当前模型；reasoning 保存会话对各模型的思考等级选择。
func (s *Registry) RetryStream(ctx context.Context, selected *Model, fallback bool, messages []llm.Message, reasoning map[string]string, prepare func(*Model, provider.Request) (provider.Request, error)) ConversationStream {
	// 1. 固定本次请求的回退链。
	models := s.chatCandidates(selected, fallback)

	return func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		// 2. 每次尝试只按实际模型准备容量与媒体，钩子 Patch 已在外层完成。
		var lastError error
		var lastModel string
		var lastResult provider.Result
		var tried []modelAttempt

		fail := func(err error) (string, provider.Result, error) {
			if len(tried) == 0 {
				return selected.Name, lastResult, err
			}
			return lastModel, lastResult, errors.Join(&attemptFailure{attempts: tried, cause: lastError}, err)
		}
		var reason, fallbackReason string
		var total records.Totals
		run := s.requestRun(ctx)

		for _, model := range models {
			p := model.Provider
			if reason != "" {
				slog.Info(fmt.Sprintf("Agent fell back to %s/%s: %s", p.Name, model.Name, reason), "provider", p.Name, "model", model.Name, "reason", reason)
			}
			if missing := model.missingModality(messages, request.Messages); missing != "" {
				fallbackReason = unsupportedModality
				reason = fmt.Sprintf("model %s does not support %s input", model.Name, missing)
				slog.Info(fmt.Sprintf("Agent skipped %s/%s: %s", p.Name, model.Name, reason), "provider", p.Name, "model", model.Name, "reason", reason)
				continue
			}
			cursor := 0
			if p.rotation != nil {
				cursor = int((p.rotation.Add(1) - 1) % uint64(len(p.keys)))
			}
			previous := -1
			for attempt := int64(1); attempt <= p.maxAttempts; attempt++ {
				index := model.availableKey(cursor)
				if index < 0 {
					if fallbackReason == "" {
						fallbackReason = "cooldown"
					}
					reason = fmt.Sprintf("all keys for model %s are cooling down", model.Name)
					break
				}
				cursor = (index + 1) % len(p.keys)
				if index == previous {
					timer := time.NewTimer(providerRetryInterval)
					select {
					case <-ctx.Done():
						timer.Stop()
						return fail(ctx.Err())
					case <-timer.C:
					}
				}

				if err := ctx.Err(); err != nil {
					return fail(err)
				}
				current, err := model.prepareRequest(ctx, request, reasoning[model.Name], prepare)
				if err != nil {
					if errors.Is(err, ErrUnsupportedInput) {
						lastError = err
						reason = err.Error()
						fallbackReason = unsupportedModality
						break
					}
					return fail(err)
				}
				// 插件轮次在请求准备完成后复核代次，覆盖转述、摘要及主模型的重试与回退。
				if turn, ok := ctx.(interface{ CheckGeneration() error }); ok {
					if err := turn.CheckGeneration(); err != nil {
						return fail(err)
					}
				}
				started := time.Now()
				previous = index
				requestName := fmt.Sprintf("Agent [%s] model %s/%s (attempt %d)", run.LogSource(), p.Name, model.Name, attempt)
				fields := []any{"run_id", run.ID, "provider", p.Name, "model", model.Name, "key", fmt.Sprintf("%d/%d", index+1, len(p.keys)), "attempt", attempt}
				slog.Info(fmt.Sprintf("%s requested with %d messages and %d tools", requestName, len(current.Messages), len(current.Tools)), fields...)
				call := model.startRequest(selected, index, fallbackReason)
				result, delivered, err := call.streamAttempt(ctx, p.keys[index].strategy, current, emit, run, &total)

				// 3. 保留最终尝试的模型与部分用量，外层观察者只接收这一次结果。失败时，已交付内容或不可重试的错误
				// 立即返回；否则在达到 maxAttempts 前重试，用尽后换下一个模型。
				lastModel, lastResult = model.Name, result
				elapsed := time.Since(started)
				fields = append(fields, "duration_ms", elapsed.Milliseconds())
				if err == nil {
					if result.Usage != nil {
						fields = result.Usage.AppendUsage(fields)
					}
					completion := fmt.Sprintf("%s completed in %s", requestName, elapsed.Round(time.Millisecond))
					if result.StopReason != "" {
						completion += " (" + string(result.StopReason) + ")"
						fields = append(fields, "stop_reason", string(result.StopReason))
					}
					slog.Info(completion, fields...)
					return model.Name, result, nil
				}
				if ctx.Err() != nil && errors.Is(err, context.Canceled) {
					return model.Name, result, err
				}
				report := provider.ClassifyError(err)
				report.Summary = s.Sanitize(report.Summary)
				tried = append(tried, modelAttempt{model: model.Name, key: index + 1, attempts: attempt, report: report})
				reasonText := string(report.Category)
				if report.StatusCode != 0 {
					reasonText += fmt.Sprintf(" (HTTP %d)", report.StatusCode)
				}
				slog.Warn(fmt.Sprintf("%s failed after %s: %s", requestName, elapsed.Round(time.Millisecond), reasonText), append(fields, "reason", report.Category, "status", report.StatusCode)...)
				if p.cooldown && report.RetryAt.After(time.Now()) {
					slot := &model.readyAt[index]
					for old := slot.Load(); old == nil || old.Before(report.RetryAt); old = slot.Load() {
						if slot.CompareAndSwap(old, &report.RetryAt) {
							break
						}
					}
				}
				if delivered || ctx.Err() != nil || !provider.Retryable(err) {
					return model.Name, result, &attemptFailure{attempts: tried, interrupted: delivered, cause: err}
				}
				fallbackReason = reasonCode(report)
				lastError = err
				reason = fmt.Sprintf("%s exhausted its attempt budget: %s", model.Name, report.Category)
			}
		}
		if lastError == nil {
			return selected.Name, lastResult, fmt.Errorf("no eligible chat model: %s", reason)
		}
		if len(tried) == 0 {
			return selected.Name, lastResult, lastError
		}
		return fail(nil)
	}
}

// prepareRequest 每次从原始请求出发，按实际候选准备上下文，再依据缩放后的图片大小分配附件预算。
func (m *Model) prepareRequest(ctx context.Context, request provider.Request, reasoning string, prepare func(*Model, provider.Request) (provider.Request, error)) (provider.Request, error) {
	// 1. 先应用候选自己的输出上限与思考等级，供请求准备方计算可用窗口。
	request.Model = m.Model
	if request.MaxTokens == 0 || request.MaxTokens > m.MaxOutputTokens {
		request.MaxTokens = m.MaxOutputTokens
	}
	request.ReasoningLevel = m.ReasoningLevel(reasoning)
	var err error
	if prepare != nil {
		request, err = prepare(m, request)
		if err != nil {
			return request, err
		}
	}

	// 2. 长耗时的转述或压缩结束后先检查取消，再处理媒体副本。
	if err := ctx.Err(); err != nil {
		return request, err
	}
	request.Messages, err = m.fitAttachments(m.fitImages(request.Messages))
	return request, err
}

// availableKey 从当前起点环查一圈，全部冷却时返回 -1。
func (m *Model) availableKey(start int) int {
	for offset := range m.Provider.keys {
		i := (start + offset) % len(m.Provider.keys)
		until := m.readyAt[i].Load()
		if until == nil || !until.After(time.Now()) {
			return i
		}
		slog.Info(fmt.Sprintf("Agent skipped %s/%s key %d until %s", m.Provider.Name, m.Name, i+1, until.Format(time.RFC3339)), "provider", m.Provider.Name, "model", m.Name, "key", fmt.Sprintf("%d/%d", i+1, len(m.Provider.keys)), "until", *until)
	}
	return -1
}

// missingModality 依次检查输入媒体和已装入对话的非工具结果图片，返回模型缺少的首个输入模态。
func (m *Model) missingModality(messages []llm.Message, prepared []provider.Message) string {
	for _, message := range messages {
		for _, part := range message.Media() {
			if modality := part.Modality(); !slices.Contains(m.InputModalities, modality) {
				return modality
			}
		}
	}
	for _, message := range prepared {
		// 工具查看的图片可以省略，由 fitImages 按模型处理。
		if len(message.ToolResults) == 0 && len(message.Images) > 0 && !m.AcceptsImages() {
			return config.ModalityImage
		}
	}
	return ""
}
