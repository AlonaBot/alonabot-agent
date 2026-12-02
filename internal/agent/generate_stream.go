package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// generateStream 处理 @agent/llm.generate.stream：调度规则同 generate，每个文本事件经 emit 交付一个增量。
// emit 失败时取消上游请求，并返回已交付部分与错误。
func (a *component) generateStream(c *sdk.ServiceContext, req llm.Request, emit func(llm.Delta) error) (llm.Response, error) {
	// 1. 与完整模式共用准入与模型解析，每次调用使用独立请求标识。
	selected, request, err := a.prepareGenerate(c, req)
	if err != nil {
		return llm.Response{}, err
	}
	// 2. 应用请求钩子，并让流增量与观察结果共用同一 RequestID。
	h, selected, request, err := a.generateHooks(c, selected, request)
	if err != nil {
		return llm.Response{}, err
	}
	requestID := h.meta.RequestID
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	var delivered strings.Builder
	var sequence uint64
	var deliveryError error // 上游取消错误与交付错误一起保留。
	started := time.Now()
	slog.InfoContext(c, fmt.Sprintf("Agent is requesting model %s", selected.name), "caller_plugin_id", c.Caller(), "request_id", requestID)
	// 3. 仅累积已交付增量；回调失败取消上游并保留交付错误。
	result, err := selected.client.Stream(ctx, request, func(event provider.Event) error {
		if event.ToolCall != nil {
			return nil
		}
		if err := emit(llm.Delta{RequestID: requestID, Sequence: sequence, Text: event.Text}); err != nil {
			deliveryError = err
			cancel()
			return err
		}
		delivered.WriteString(event.Text)
		sequence++
		return nil
	})

	// 4. 仅汇总已确认交付的文本，错误与已有结果一起返回。
	response := llm.Response{Text: delivered.String(), Model: selected.name, StopReason: string(result.StopReason)}
	if err != nil && deliveryError == nil {
		err = fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}
	err = errors.Join(err, deliveryError)
	if result.Usage != nil {
		response.InputTokens = &result.Usage.InputTokens
		response.OutputTokens = &result.Usage.OutputTokens
		db, openError := gormdb.Open(c)
		if openError != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", errModelUsage, openError))
		} else if usageError := recordUsage(c, db, selected.name, time.Now(), result.Usage); usageError != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", errModelUsage, usageError))
		}
	}
	fields := []any{"caller_plugin_id", c.Caller(), "request_id", requestID, "provider", selected.provider.name, "model", selected.model, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
	}
	if err != nil {
		slog.WarnContext(c, fmt.Sprintf("Agent model %s failed: %s", selected.name, providerErrorKind(err)), fields...)
	} else {
		slog.InfoContext(c, fmt.Sprintf("Agent model %s completed", selected.name), fields...)
	}
	// 5. 观察者在最终错误及用量确定后执行，覆盖成功与部分交付失败。
	h.onResponse(c, response, err)
	return response, err
}
