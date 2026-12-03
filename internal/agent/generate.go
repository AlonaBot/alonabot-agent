package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// generate 处理 @agent/llm.generate：准入校验后只调度 BeforeRequest 与 OnResponse，向所选模型发送一次请求。
// 失败时与错误一起返回已生成的部分文本和实际模型，供 OnResponse 观察。
func (a *component) generate(c *sdk.ServiceContext, req llm.Request) (response llm.Response, generationError error) {
	// 1. 校验独立生成的准入、模型与消息。
	selected, request, err := a.prepareGenerate(c, req)
	if err != nil {
		return llm.Response{}, err
	}

	// 2. 请求钩子只应用一次；defer 观察后续生成或用量记录的最终结果。
	h, selected, request, err := a.generateHooks(c, selected, request)
	if err != nil {
		return llm.Response{}, err
	}
	defer func() { h.onResponse(c, response, generationError) }()

	// 3. 使用 Patch 后的请求生成文本，失败时同样保留实际模型与部分输出。
	caller := c.Caller()
	c.Logger().InfoContext(c, fmt.Sprintf("Agent is requesting model %s", selected.name), "caller_plugin_id", caller, "provider", selected.provider.name, "model", selected.model)

	var text strings.Builder
	started := time.Now()

	result, err := selected.client.Stream(c, request, func(event provider.Event) error {
		text.WriteString(event.Text)
		return nil
	})

	fields := []any{"caller_plugin_id", caller, "provider", selected.provider.name, "model", selected.model, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
	}

	response = responseFrom(selected.name, text.String(), result)
	if err != nil {
		kind := providerErrorKind(err)
		c.Logger().WarnContext(c, fmt.Sprintf("Agent model %s failed: %s", selected.name, kind), append(fields, "error_kind", kind)...)
		return response, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}
	c.Logger().InfoContext(c, fmt.Sprintf("Agent model %s completed in %s", selected.name, time.Since(started).Round(time.Millisecond)), fields...)

	// 4. 有用量时先写入用量表（失败返回 errModelUsage，响应仍带已生成文本），再填入 Input/OutputTokens（0 也保留）；无用量时保持 nil。
	response = llm.Response{Text: text.String(), Model: selected.name, StopReason: string(result.StopReason)}

	if result.Usage != nil {
		db, err := gormdb.Open(c)
		if err != nil {
			return response, fmt.Errorf("%w: %w", errModelUsage, err)
		}
		if err := recordUsage(c, db, selected.name, time.Now(), result.Usage); err != nil {
			return response, fmt.Errorf("%w: %w", errModelUsage, err)
		}
		response.InputTokens = &result.Usage.InputTokens
		response.OutputTokens = &result.Usage.OutputTokens
	}

	return response, nil
}

// allowModelService 只放行列在 llm_service_allowed_plugins 中的直接调用方，"*" 放行所有插件；
// 调用方为空时总是拒绝，错误为 PermissionDenied。
func (a *component) allowModelService(c *sdk.ServiceContext) error {
	caller := c.Caller()
	allowed := a.config.llmServiceAllowedPlugins
	if caller == "" || !slices.Contains(allowed, "*") && !slices.Contains(allowed, caller) {
		return errcode.PermissionDenied.New("text generation access denied")
	}
	return nil
}

// prepareGenerate 校验独立生成请求并选定模型，返回可直接发送的 Provider 请求。未指定模型时使用 Profile 的
// chat_model，MaxOutputTokens 为 0 时使用模型的 maxTokens；错误都带 errcode，可直接返回给调用方。
func (a *component) prepareGenerate(c *sdk.ServiceContext, req llm.Request) (*configuredModel, provider.Request, error) {
	// 1. 按 Core 认证的直接调用方做准入，校验消息、角色与输出上限，并解析模型。
	if err := a.allowModelService(c); err != nil {
		return nil, provider.Request{}, err
	}
	if len(req.Messages) == 0 {
		return nil, provider.Request{}, errcode.InvalidArgument.New("messages must not be empty")
	}
	for _, message := range req.Messages {
		if message.Role != roleUser && message.Role != roleAssistant {
			return nil, provider.Request{}, errcode.InvalidArgument.New("message role must be user or assistant")
		}
	}
	if req.MaxOutputTokens < 0 {
		return nil, provider.Request{}, errcode.InvalidArgument.New("max_output_tokens must be non-negative")
	}

	name := req.Model
	if name == "" {
		name = c.Config().String("chat_model")
		if name == "" {
			return nil, provider.Request{}, errcode.FailedPrecondition.New("no chat model is configured")
		}
	}
	selected := a.config.model(name)
	if selected == nil || selected.modelType != modelChat {
		return nil, provider.Request{}, errcode.InvalidArgument.New("unknown chat model")
	}

	// 2. 组装 Provider 请求：输出上限为 0 时取模型上限，System 非空时作为首条 system 消息，其后依次为各条消息。
	request := provider.Request{MaxTokens: req.MaxOutputTokens}
	if request.MaxTokens == 0 {
		request.MaxTokens = selected.maxTokens
	}
	if req.System != "" {
		request.Messages = append(request.Messages, provider.Message{Role: roleSystem, Content: req.System})
	}
	for _, message := range req.Messages {
		request.Messages = append(request.Messages, provider.Message{Role: string(message.Role), Content: message.Text})
	}

	return selected, request, nil
}

// providerErrorKind 只按错误类型分类，Provider 的任意说明可能包含请求正文。
func providerErrorKind(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	var network net.Error
	if errors.As(err, &network) {
		if network.Timeout() {
			return "timeout"
		}
		return "network_error"
	}
	return "provider_error"
}
