package runtime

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
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// GenerateStream 应用请求级钩子并交付有序文本增量，发送失败时取消上游并保留部分结果。
func (a *Engine) GenerateStream(c *sdk.RPCContext, input llm.Request, emit func(llm.Delta) error) (response llm.Response, generationError error) {
	// 1. 与 generate 共用 prepareGenerate，完成准入、模型选择和请求组装。
	run := records.New(c, "", "", a.Configuration.Sanitize)
	run.Event("run", "running")
	defer func() { run.Finish(response.Text, false, generationError) }()
	selected, request, err := a.prepareGenerate(c, input)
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

	var delivered strings.Builder
	var sequence uint64
	var deliveryError error // emit 的失败；Stream 随之返回的取消错误在步骤 4 与它合并。
	started := time.Now()
	slog.Info(fmt.Sprintf("Agent is requesting model %s", selected.Name), "caller_plugin_id", c.Caller(), "request_id", requestID)

	// 3. 仅累积已交付增量；回调失败取消上游并保留交付错误。
	stream := a.generateStream(ctx, c, selected, input)
	actual, result, err := stream(request, func(event provider.Event) error {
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

	// 4. 以已交付文本构造响应，合并 Provider 与交付错误；有用量时填入并写入用量表，再记录完成或失败日志。
	selected = a.Configuration.Model(actual)
	response = h.GenerateResponse(actual, delivered.String(), result.StopReason)
	if err != nil && deliveryError == nil {
		err = fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}
	err = errors.Join(err, deliveryError)

	if result.Usage != nil {
		db, openError := gormdb.Open(c)
		if openError != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, openError))
		} else if usageError := agentconfig.RecordUsage(c, db, selected.Name, time.Now(), result.Usage); usageError != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, usageError))
		}
	}

	fields := []any{"caller_plugin_id", c.Caller(), "request_id", requestID, "provider", selected.Provider.Name, "model", selected.Model, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = result.Usage.AppendUsage(fields)
	}

	if err != nil {
		slog.Warn(fmt.Sprintf("Agent model %s failed: %s", selected.Name, agentconfig.ProviderErrorCategory(err)), fields...)
	} else {
		slog.Info(fmt.Sprintf("Agent model %s completed", selected.Name), fields...)
	}

	// 5. 观察者在最终错误及用量确定后执行，覆盖成功与部分交付失败。
	h.OnResponse(c, response, err)
	return response, err
}
