package agent

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/AlonaBot/alonabot-agent/provider"
)

const providerRetryInterval = time.Second

// conversationStream 返回实际作答的模型配置名与该次请求的结果。
type conversationStream func(provider.Request, func(provider.Event) error) (string, provider.Result, error)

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

// Error 只返回最后一次失败的原因；回退链记录由 formatProviderError 展示。
func (e *attemptFailure) Error() string { return e.cause.Error() }

// Unwrap 返回最后一次失败的原始错误。
func (e *attemptFailure) Unwrap() error { return e.cause }

// retryStream 返回的 stream 在每次调用时依次尝试 selected 与去重后的回退模型。可重试错误在同一模型内最多尝试
// maxAttempts 次，每次重试或换模型前等待 providerRetryInterval；已向外层交付内容或错误不可重试时立即返回，不再回退。
func (s *configuration) retryStream(ctx context.Context, logger *slog.Logger, selected *configuredModel, prepare func(*configuredModel, provider.Request) (provider.Request, error)) conversationStream {
	// 1. 固定去重后的回退链，沿用调用方携带 trace 的 logger。
	models := []*configuredModel{selected}
	seen := map[string]bool{selected.name: true}
	for _, name := range s.fallbackChatModels {
		if !seen[name] {
			models = append(models, s.model(name))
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
				current.MaxTokens = model.maxTokens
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
				logger.InfoContext(ctx, fmt.Sprintf("Agent is requesting model %s (attempt %d)", model.name, attempt), "model", model.name, "attempt", attempt)
				delivered := false
				result, err := model.client.Stream(ctx, current, func(event provider.Event) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					delivered = delivered || event.Text != "" || event.ToolCall != nil
					return emit(event)
				})

				// 3. 保留最终尝试的模型与部分用量，外层观察者只接收这一次结果。失败时，已交付内容或不可重试的错误
				// 立即返回；否则在达到 maxAttempts 前重试，用尽后换下一个模型。
				lastModel, lastResult = model.name, result
				if err == nil {
					fields := []any{"model", model.name, "duration_ms", time.Since(started).Milliseconds()}
					if result.Usage != nil {
						fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
					}
					logger.InfoContext(ctx, fmt.Sprintf("Agent model %s completed in %s", model.name, time.Since(started).Round(time.Millisecond)), fields...)
					return model.name, result, nil
				}
				logger.WarnContext(ctx, "provider conversation request failed", "model", model.name, "attempt", attempt, "error", err)
				if ctxErr := ctx.Err(); ctxErr != nil {
					return "", provider.Result{}, ctxErr
				}
				modelError = err
				if delivered || !provider.Retryable(err) {
					tried = append(tried, modelAttempt{model: model.name, attempts: attempts, report: provider.ClassifyError(err)})
					return model.name, result, &attemptFailure{attempts: tried, interrupted: delivered, cause: err}
				}
				lastError = err
				if attempt == s.maxAttempts {
					break
				}
			}

			if modelError != nil {
				tried = append(tried, modelAttempt{model: model.name, attempts: attempts, report: provider.ClassifyError(modelError)})
			}
		}

		return lastModel, lastResult, &attemptFailure{attempts: tried, cause: lastError}
	}
}
