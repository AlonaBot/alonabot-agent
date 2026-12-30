package generation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// GenerateStream 应用请求级钩子并交付有序文本增量，发送失败时取消上游并保留部分结果。
func (a *Service) GenerateStream(c *sdk.RPCContext, input llm.Request, emit func(llm.Delta) error) (response llm.Response, generationError error) {
	// 1. 与 generate 共用 Prepare，完成准入、模型选择和请求组装。
	run := records.New(c, "", "", a.Models.Sanitize)
	run.Event("run", "running")
	var filtered bool
	defer func() { run.Finish(response.Text(), filtered, generationError) }()
	selected, request, err := a.Prepare(c, input)
	if err != nil {
		return llm.Response{}, err
	}

	// 2. 应用请求钩子，并让流增量与观察结果共用同一 RequestID。
	h, selected, request, err := a.Hooks.GenerateHooks(c, run, selected, request, input.Messages)
	if err != nil {
		return llm.Response{}, err
	}
	requestID := h.Meta.RequestID
	ctx, cancel := context.WithCancel(run.Context(c))
	defer cancel()

	var delivered []ai.Part
	var sequence uint64
	var deliveryError error // emit 的失败；Stream 随之返回的取消错误在步骤 4 与它合并。
	started := time.Now()
	slog.Debug(fmt.Sprintf("Agent is preparing a stream for %s with model %s", c.Caller(), selected.Name), "caller_plugin_id", c.Caller(), "request_id", requestID)

	// 3. 仅累积已交付增量；回调失败取消上游并保留交付错误。
	stream := a.generateStream(ctx, c, selected, input)
	actual, result, err := h.RewriteStream(ctx, stream)(request, func(event provider.Event) error {
		if event.Text == "" && event.Media == nil {
			return nil
		}
		part := ai.Text(event.Text)
		if event.Media != nil {
			var err error
			part, err = Share(c, *event.Media)
			if err != nil {
				deliveryError = err
				cancel()
				return err
			}
		}
		if err := emit(llm.Delta{RequestID: requestID, Sequence: sequence, Part: part}); err != nil {
			deliveryError = err
			cancel()
			return err
		}
		delivered = append(delivered, part)
		sequence++
		return nil
	})

	filtered = h.EndReason == hooks.Filtered

	// 4. 以已交付文本构造响应，合并 Provider 与交付错误并记录结果。
	selected = a.Models.Model(actual)
	response = h.GenerateResponse(actual, delivered, result.StopReason)
	var hookFailure *hooks.Failure
	if err != nil && errcode.Of(err) == 0 && deliveryError == nil && !errors.As(err, &hookFailure) {
		err = fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}
	err = errors.Join(err, deliveryError)

	fields := []any{"caller_plugin_id", c.Caller(), "request_id", requestID, "provider", selected.Provider.Name, "model", selected.Model, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = result.Usage.AppendUsage(fields)
	}

	if err != nil {
		slog.Warn(fmt.Sprintf("Agent stream for %s with model %s failed: %s", c.Caller(), selected.Name, models.ProviderErrorCategory(err)), fields...)
	} else {
		slog.Debug(fmt.Sprintf("Agent delivered the %s stream to %s", selected.Name, c.Caller()), fields...)
	}

	// 5. 观察者在最终错误及用量确定后执行，覆盖成功与部分交付失败。
	h.OnResponse(c, response, err)
	return response, err
}
