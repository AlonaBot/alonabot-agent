package config

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const providerRetryInterval = time.Second

// ConversationStream 逐事件交付本次请求，返回实际模型、部分用量及完整失败原因。
type ConversationStream func(provider.Request, func(provider.Event) error) (string, provider.Result, error)

// modelAttempt 记录单个模型配置在一次请求中的尝试次数与最终失败报告。
type modelAttempt struct {
	model    string
	attempts int64
	report   provider.ErrorReport
}

// attemptFailure 保留回退链中每个模型的失败记录。
type attemptFailure struct {
	attempts    []modelAttempt
	interrupted bool  // 失败前已向外层交付过文本或工具调用，不能再重试或回退。
	cause       error // 最后一次失败的原始错误。
}

// Error 返回回退链最后一次失败的说明，展示规则由调用入口决定。
func (e *attemptFailure) Error() string { return e.cause.Error() }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *attemptFailure) Unwrap() error { return e.cause }

// RetryStream 固定去重的回退链，按配置尝试当前模型；已交付内容后返回完整失败记录。
func (s *Configuration) RetryStream(ctx context.Context, selected *Model, prepare func(*Model, provider.Request) (provider.Request, error)) ConversationStream {
	// 1. 固定去重后的回退链，保持配置中的候选顺序。
	models := []*Model{selected}
	seen := map[string]bool{selected.Name: true}
	for _, name := range s.fallbackChatModels {
		if !seen[name] {
			models = append(models, s.Model(name))
			seen[name] = true
		}
	}

	return func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		// 2. 每次尝试只按实际模型准备容量与图片，钩子 Patch 已在外层完成。
		var lastError error
		var lastModel string
		var lastResult provider.Result
		var tried []modelAttempt

		for _, model := range models {
			var modelError error
			var attempts int64

			for attempt := int64(1); ; attempt++ {
				if lastError != nil {
					timer := time.NewTimer(providerRetryInterval)
					select {
					case <-ctx.Done():
						timer.Stop()
						return "", provider.Result{}, ctx.Err()
					case <-timer.C:
					}
				}

				if err := ctx.Err(); err != nil {
					return "", provider.Result{}, err
				}
				current := request
				current.Model = model.Model
				current.MaxTokens = model.MaxTokens
				if prepare != nil {
					var err error
					current, err = prepare(model, current)
					if err != nil {
						return "", provider.Result{}, err
					}
				}
				if err := ctx.Err(); err != nil {
					return "", provider.Result{}, err
				}

				started := time.Now()
				attempts = attempt
				slog.Info(fmt.Sprintf("Agent is requesting model %s (attempt %d)", model.Name, attempt), "model", model.Name, "attempt", attempt)
				delivered := false
				result, err := model.Provider.Strategy.Stream(ctx, current, func(event provider.Event) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					delivered = delivered || event.Text != "" || event.ToolCall != nil
					return emit(event)
				})

				// 3. 保留最终尝试的模型与部分用量，外层观察者只接收这一次结果。失败时，已交付内容或不可重试的错误
				// 立即返回；否则在达到 maxAttempts 前重试，用尽后换下一个模型。
				lastModel, lastResult = model.Name, result
				if err == nil {
					fields := []any{"model", model.Name, "duration_ms", time.Since(started).Milliseconds()}
					if result.Usage != nil {
						fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
					}
					slog.Info(fmt.Sprintf("Agent model %s completed in %s", model.Name, time.Since(started).Round(time.Millisecond)), fields...)
					return model.Name, result, nil
				}
				slog.Warn("provider conversation request failed", "model", model.Name, "attempt", attempt, "error", err)
				if ctxErr := ctx.Err(); ctxErr != nil {
					return "", provider.Result{}, ctxErr
				}
				modelError = err
				if delivered || !provider.Retryable(err) {
					tried = append(tried, modelAttempt{model: model.Name, attempts: attempts, report: provider.ClassifyError(err)})
					return model.Name, result, &attemptFailure{attempts: tried, interrupted: delivered, cause: err}
				}
				lastError = err
				if attempt == s.maxAttempts {
					break
				}
			}

			if modelError != nil {
				tried = append(tried, modelAttempt{model: model.Name, attempts: attempts, report: provider.ClassifyError(modelError)})
			}
		}

		return lastModel, lastResult, &attemptFailure{attempts: tried, cause: lastError}
	}
}
