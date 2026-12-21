package generation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Service 通过共享配置选择模型，并在请求级钩子中记录生成结果。
type Service struct {
	Configuration *agentconfig.Configuration
	Models        *models.Registry
	Hooks         *hooks.Dispatcher
}

// allPlugins 表示允许名单配置覆盖所有插件。
const allPlugins = "*"

// AllowPlugins 按允许名单配置校验插件准入，名单包含 "*" 时允许全部插件。
func AllowPlugins(caller string, allowed []string, denied string) error {
	if caller == "" || !slices.Contains(allowed, allPlugins) && !slices.Contains(allowed, caller) {
		return errcode.PermissionDenied.New(denied)
	}
	return nil
}

// Generate 应用请求级钩子并生成一次文本，失败时保留实际模型和部分正文。
func (a *Service) Generate(c *sdk.RPCContext, input llm.Request) (response llm.Response, generationError error) {
	// 1. 校验独立生成的准入、模型与消息。
	run := records.New(c, "", "", a.Models.Sanitize)
	run.Event("run", "running")
	defer func() { run.Finish(response.Text, false, generationError) }()
	selected, request, err := a.Prepare(c, input)
	if err != nil {
		return llm.Response{}, err
	}

	// 2. 请求钩子只应用一次；defer 观察后续生成或用量记录的最终结果。
	h, selected, request, err := a.Hooks.GenerateHooks(c, run, selected, request, input.Messages)
	if err != nil {
		return llm.Response{}, err
	}
	defer func() { h.OnResponse(c, response, generationError) }()

	// 3. 使用 Patch 后的请求生成文本，失败时同样保留实际模型与部分输出。
	var text strings.Builder
	stream := a.generateStream(run.Context(c), c, selected, input)
	actual, result, err := stream(request, func(event provider.Event) error {
		text.WriteString(event.Text)
		return nil
	})

	response = h.GenerateResponse(actual, text.String(), result.StopReason)
	if err != nil {
		return response, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}

	// 4. 将用量归到实际模型，写入失败时仍返回生成结果。
	if result.Usage != nil {
		db, err := gormdb.Open(c)
		if err != nil {
			return response, fmt.Errorf("%w: %w", models.ErrModelUsage, err)
		}
		if err := models.RecordUsage(c, db, actual, time.Now(), result.Usage); err != nil {
			return response, fmt.Errorf("%w: %w", models.ErrModelUsage, err)
		}
	}

	return response, nil
}

// AllowModelService 按 Core 认证的直接调用方校验模型服务准入。
func (a *Service) AllowModelService(c *sdk.RPCContext) error {
	return AllowPlugins(c.Caller(), a.Configuration.LLMServiceAllowedPlugins, "text generation access denied")
}

// Prepare 校验独立生成请求并选择聊天模型，构造应用请求钩子所需的 Provider 输入。
func (a *Service) Prepare(c *sdk.RPCContext, input llm.Request) (*models.Model, provider.Request, error) {
	// 1. 按 Core 认证的直接调用方做准入，校验消息、角色与输出上限，并解析模型。
	if err := a.AllowModelService(c); err != nil {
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
	selected := a.Models.Model(name)
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return nil, provider.Request{}, errcode.InvalidArgument.New("unknown chat model")
	}

	// 2. 保留调用方的输出上限，零值在候选模型确定后解析。
	request := provider.Request{MaxTokens: input.MaxOutputTokens}
	if input.System != "" {
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleSystem, Content: input.System})
	}
	for _, message := range input.Messages {
		request.Messages = append(request.Messages, provider.Message{Role: string(message.Role), Content: message.Text})
	}

	return selected, request, nil
}

// generateStream 为两种生成入口按实际候选准备媒体，系统消息占据首位。
func (a *Service) generateStream(ctx context.Context, c *sdk.RPCContext, selected *models.Model, input llm.Request) models.ConversationStream {
	return a.Models.RetryStream(ctx, selected, input.Model == "" || input.Fallback, input.Messages, nil, func(model *models.Model, current provider.Request) (provider.Request, error) {
		current.Messages = slices.Clone(current.Messages)
		return current, a.AttachMedia(ctx, c, model, current.Messages[1:], input.Messages)
	})
}

// AttachMedia 按最终模型与消息角色读取图片或生成转述，目标切片从第一条非系统消息开始。
func (a *Service) AttachMedia(ctx context.Context, c *sdk.RPCContext, selected *models.Model, targets []provider.Message, messages []llm.Message) error {
	for i, m := range messages {
		var captions strings.Builder
		for _, part := range m.Media {
			modality := part.Modality()
			caption := a.Models.Model(c.Config().String("image_caption_model"))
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
			text, err := a.DescribeImage(ctx, db, caption, image)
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
