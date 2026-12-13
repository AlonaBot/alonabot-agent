package runtime

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// allModelServicePlugins 表示独立模型服务配置允许所有插件。
const allModelServicePlugins = "*"

// Generate 应用请求级钩子并生成一次文本，失败时保留实际模型和部分正文。
func (a *Engine) Generate(c *sdk.RPCContext, input llm.Request) (response llm.Response, generationError error) {
	// 1. 校验独立生成的准入、模型与消息。
	selected, request, err := a.prepareGenerate(c, input)
	if err != nil {
		return llm.Response{}, err
	}

	// 2. 请求钩子只应用一次；defer 观察后续生成或用量记录的最终结果。
	h, selected, request, err := a.generateRequest(c, selected, request, input.Messages)
	if err != nil {
		return llm.Response{}, err
	}
	defer func() { h.OnResponse(c, response, generationError) }()

	// 3. 使用 Patch 后的请求生成文本，失败时同样保留实际模型与部分输出。
	caller := c.Caller()
	slog.Info(fmt.Sprintf("Agent is requesting model %s", selected.Name), "caller_plugin_id", caller, "provider", selected.Provider.Name, "model", selected.Model)

	var text strings.Builder
	started := time.Now()

	result, err := selected.Provider.Strategy.Stream(c, request, func(event provider.Event) error {
		text.WriteString(event.Text)
		return nil
	})

	fields := []any{"caller_plugin_id", caller, "provider", selected.Provider.Name, "model", selected.Model, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
	}

	response = agenthooks.ResponseFrom(selected.Name, text.String(), result)
	if err != nil {
		category := agentconfig.ProviderErrorCategory(err)
		slog.Warn(fmt.Sprintf("Agent model %s failed: %s", selected.Name, category), append(fields, "error_kind", category)...)
		return response, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}
	slog.Info(fmt.Sprintf("Agent model %s completed in %s", selected.Name, time.Since(started).Round(time.Millisecond)), fields...)

	// 4. 有用量时先写入用量表（失败返回 errModelUsage，响应仍带已生成文本），再填入 Input/OutputTokens（0 也保留）；无用量时保持 nil。
	response = llm.Response{Text: text.String(), Model: selected.Name, StopReason: string(result.StopReason)}

	if result.Usage != nil {
		db, err := gormdb.Open(c)
		if err != nil {
			return response, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, err)
		}
		if err := agentconfig.RecordUsage(c, db, selected.Name, time.Now(), result.Usage); err != nil {
			return response, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, err)
		}
		response.InputTokens = &result.Usage.InputTokens
		response.OutputTokens = &result.Usage.OutputTokens
	}

	return response, nil
}

// allowModelService 按 Core 认证的直接调用方校验模型服务准入。
func (a *Engine) allowModelService(c *sdk.RPCContext) error {
	caller := c.Caller()
	allowed := a.Configuration.LLMServiceAllowedPlugins
	if caller == "" || !slices.Contains(allowed, allModelServicePlugins) && !slices.Contains(allowed, caller) {
		return errcode.PermissionDenied.New("text generation access denied")
	}
	return nil
}

// prepareGenerate 校验独立生成请求并选择聊天模型，构造应用请求钩子所需的 Provider 输入。
func (a *Engine) prepareGenerate(c *sdk.RPCContext, input llm.Request) (*agentconfig.Model, provider.Request, error) {
	// 1. 按 Core 认证的直接调用方做准入，校验消息、角色与输出上限，并解析模型。
	if err := a.allowModelService(c); err != nil {
		return nil, provider.Request{}, err
	}
	if err := llm.Validate(input); err != nil {
		return nil, provider.Request{}, err
	}

	name := input.Model
	if name == "" {
		name = c.Config().String("chat_model")
		if name == "" {
			return nil, provider.Request{}, errcode.FailedPrecondition.New("no chat model is configured")
		}
	}
	selected := a.Configuration.Model(name)
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return nil, provider.Request{}, errcode.InvalidArgument.New("unknown chat model")
	}

	// 2. 组装 Provider 请求：输出上限为 0 时取模型上限，System 非空时作为首条 system 消息，其后依次为各条消息。
	request := provider.Request{MaxTokens: input.MaxOutputTokens}
	if request.MaxTokens == 0 {
		request.MaxTokens = selected.MaxTokens
	}
	if input.System != "" {
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleSystem, Content: input.System})
	}
	for _, message := range input.Messages {
		request.Messages = append(request.Messages, provider.Message{Role: string(message.Role), Content: message.Text})
	}

	return selected, request, nil
}

// generateRequest 按钩子选定的模型处理原始授权，系统消息占据首位。
func (a *Engine) generateRequest(c *sdk.RPCContext, selected *agentconfig.Model, request provider.Request, messages []llm.Message) (*agenthooks.Run, *agentconfig.Model, provider.Request, error) {
	h, selected, request, err := a.Hooks.GenerateHooks(c, selected, request, messages)
	if err != nil {
		return h, selected, request, err
	}
	return h, selected, request, a.attachMedia(c, selected, request.Messages[1:], messages)
}

// attachMedia 按最终模型与消息角色读取图片或生成转述，目标切片从第一条非系统消息开始。
func (a *Engine) attachMedia(c *sdk.RPCContext, selected *agentconfig.Model, targets []provider.Message, messages []llm.Message) error {
	for i, m := range messages {
		var captions strings.Builder
		for _, part := range m.Media {
			modality := part.Modality()
			caption := a.Configuration.Model(c.Config().String("image_caption_model"))
			direct := selected.AcceptsImages() && m.Role == llm.RoleUser
			if modality != agentconfig.ModalityImage || !direct && (caption == nil || !caption.AcceptsImages()) {
				return errcode.FailedPrecondition.New(fmt.Sprintf("model %s does not support %s input for %s", selected.Name, modality, m.Role))
			}
			image, err := agentmemory.ReadTokenImage(c, message.MediaSource{MediaRef: part.Token}, part.MIME)
			if err != nil {
				return fmt.Errorf("read image: %w", err)
			}
			target := &targets[i]
			if direct {
				target.Images = append(target.Images, image)
				continue
			}
			db, err := gormdb.Open(c)
			if err != nil {
				return err
			}
			text, err := a.describeImage(c, db, caption, image)
			if err != nil {
				return err
			}
			captions.WriteString(text)
		}
		if captions.Len() > 0 {
			targets[i].Content = captions.String() + targets[i].Content
		}
	}
	return nil
}
