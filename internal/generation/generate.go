package generation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Service 通过共享配置选择模型，并在请求级钩子中记录生成结果。
type Service struct {
	Images        messaging.TokenImages
	Configuration *agentconfig.Configuration
	Models        interface {
		Model(string) *models.Model
		Sanitize(string) string
		RetryStream(context.Context, *models.Model, bool, []llm.Message, map[string]string, func(*models.Model, provider.Request) (provider.Request, error)) models.ConversationStream
		Transcribe(context.Context, *models.Model, []byte, ai.MediaPart) (speech.TranscribeResponse, error)
	}
	Hooks interface {
		GenerateHooks(*sdk.RPCContext, *records.Run, *models.Model, provider.Request, []llm.Message) (*hooks.Run, *models.Model, provider.Request, error)
	}
}

// Generate 应用请求级钩子并生成一次文本，失败时保留实际模型和部分正文。
func (a *Service) Generate(c *sdk.RPCContext, input llm.Request) (response llm.Response, generationError error) {
	// 1. 校验独立生成的准入、模型与消息。
	run := records.New(c, "", "", a.Models.Sanitize)
	run.MarkRunning()
	defer func() { run.Finish(response.Text(), false, generationError) }()
	selected, request, err := a.Prepare(c, input)
	if err != nil {
		return llm.Response{}, err
	}

	// 2. 请求钩子只应用一次；defer 观察生成的最终结果。
	h, selected, request, err := a.Hooks.GenerateHooks(c, run, selected, request, input.Messages)
	if err != nil {
		return llm.Response{}, err
	}
	defer func() { h.OnResponse(c, response, generationError) }()

	// 3. 使用 Patch 后的请求生成文本，失败时同样保留实际模型与部分输出。
	var content []ai.Part
	stream := a.generateStream(run.Context(c), c, selected, input)
	actual, result, err := stream(request, func(event provider.Event) error {
		if event.Media != nil {
			part, err := Share(c, *event.Media)
			if err != nil {
				return err
			}
			content = append(content, part)
		} else if event.Text != "" {
			content = append(content, ai.Text(event.Text))
		}
		return nil
	})

	response = h.GenerateResponse(actual, content, result.StopReason)
	if err != nil && errcode.Of(err) != 0 {
		return response, err
	}
	if err != nil {
		return response, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider generation failed"), err)
	}

	generationError = h.RewriteResponse(c, &response)
	return response, generationError
}

// AllowModelService 校验 Core 认证的直接调用插件身份。
func AllowModelService(c *sdk.RPCContext) error {
	if c.Caller() == "" {
		return errcode.PermissionDenied.New("model service requires an authenticated plugin caller")
	}
	return nil
}

// Prepare 校验独立生成请求并选择聊天模型，构造应用请求钩子所需的 Provider 输入。
func (a *Service) Prepare(c *sdk.RPCContext, input llm.Request) (*models.Model, provider.Request, error) {
	// 1. 按 Core 认证的直接调用方做准入，校验消息、角色与输出上限，并解析模型。
	if err := AllowModelService(c); err != nil {
		return nil, provider.Request{}, err
	}
	if err := llm.Validate(input); err != nil {
		return nil, provider.Request{}, err
	}

	name := input.Model
	if name == "" {
		name = c.Config().String(agentconfig.ChatModelKey)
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
		request.Messages = append(request.Messages, provider.Message{Role: string(message.Role), Content: message.Text()})
	}

	return selected, request, nil
}

// generateStream 为两种生成入口按实际候选准备媒体，系统消息占据首位。
func (a *Service) generateStream(ctx context.Context, c *sdk.RPCContext, selected *models.Model, input llm.Request) models.ConversationStream {
	return a.Models.RetryStream(ctx, selected, input.Model == "" || input.Fallback, nil, nil, func(model *models.Model, current provider.Request) (provider.Request, error) {
		current.Messages = slices.Clone(current.Messages)
		return current, a.AttachMedia(ctx, c, model, current.Messages[1:], input.Messages)
	})
}

// AttachMedia 在每次尝试的副本上按原位置直传、转述或转写。
func (a *Service) AttachMedia(ctx context.Context, c *sdk.RPCContext, model *models.Model, targets []provider.Message, messages []llm.Message) error {
	for i, m := range messages {
		if len(m.Media()) == 0 {
			continue
		}
		if i >= len(targets) || targets[i].Role != string(m.Role) {
			return errcode.InvalidArgument.Errorf("hook removed or changed role of media message %d", i)
		}
		target := &targets[i]
		patched := target.Ordered
		target.Ordered = nil
		if len(patched) != len(m.Content) && target.Content != m.Text() {
			return errcode.InvalidArgument.Errorf("hook changed flattened text of multimodal message %d", i)
		}
		var text strings.Builder
		for j, p := range m.Content {
			block := provider.Block{Text: p.Text}
			if len(patched) == len(m.Content) {
				block.Text = patched[j].Text
			}
			if p.Media != nil {
				var err error
				block, err = a.preparePart(ctx, c, model, m.Role, *p.Media)
				if err != nil {
					return fmt.Errorf("message %d part %d: %w", i, j, err)
				}
				if part := block.Media; part != nil {
					if part.Modality() == agentconfig.ModalityImage {
						target.Images = append(target.Images, provider.Image{MediaType: part.MediaType, Data: part.Bytes})
					} else {
						target.Inline = append(target.Inline, *part)
					}
				}
			}
			text.WriteString(block.Text)
			target.Ordered = append(target.Ordered, block)
		}
		target.Content = text.String()
	}
	return nil
}

// preparePart 只把协议和模型同时接受的媒体交给供应商。
func (a *Service) preparePart(ctx context.Context, c *sdk.RPCContext, model *models.Model, role llm.Role, ref ai.MediaPart) (provider.Block, error) {
	unsupported := fmt.Errorf("%w: model %s does not support %s input for %s", models.ErrUnsupportedInput, model.Name, ref.MIME, role)
	src := message.MediaSource{MediaRef: ref.Token}
	if ref.Modality() == agentconfig.ModalityImage {
		direct := model.AcceptsImages() && role == llm.RoleUser
		caption := a.Models.Model(c.Config().String(agentconfig.ImageCaptionModelKey))
		if !direct && (caption == nil || !caption.AcceptsImages()) {
			return provider.Block{}, unsupported
		}
		image, err := a.Images.ReadTokenImage(ctx, src, ref.MIME)
		if err != nil {
			return provider.Block{}, err
		}
		if direct {
			return provider.Block{Media: &provider.InlineAttachment{MediaType: image.MediaType, Bytes: image.Data}}, nil
		}
		text, err := a.DescribeImage(ctx, caption, c.Config().String(agentconfig.ImageCaptionPromptKey), image)
		return provider.Block{Text: text}, err
	}
	part := provider.InlineAttachment{MediaType: ref.MIME}
	direct := role == llm.RoleUser && model.ModelType == agentconfig.ModelChat && model.AcceptsInline(part)
	transcription := a.Models.Model(c.Config().String(agentconfig.AudioTranscriptionModelKey))
	if !direct && (ref.Modality() != "audio" || transcription == nil || transcription.ModelType != agentconfig.ModelSpeechToText) {
		return provider.Block{}, unsupported
	}
	reader, err := media.Open(ctx, src)
	if err != nil {
		return provider.Block{}, err
	}
	part.Bytes, err = io.ReadAll(reader)
	if err = errors.Join(err, reader.Close()); err != nil {
		return provider.Block{}, err
	}
	if direct {
		return provider.Block{Media: &part}, nil
	}
	response, err := a.Models.Transcribe(ctx, transcription, part.Bytes, ref)
	if err != nil {
		return provider.Block{}, err
	}
	if response.Text == "" {
		return provider.Block{}, errors.New("empty audio transcription")
	}
	return provider.Block{Text: response.Text}, nil
}

// Share 将完成的附件上传一次，只向调用插件授予当前聊天的发送权。
func Share(c *sdk.RPCContext, part provider.InlineAttachment) (ai.Part, error) {
	ref, err := media.Upload(c, bytes.NewReader(part.Bytes), part.MediaType)
	if err != nil {
		return ai.Part{}, fmt.Errorf("upload generated media: %w", err)
	}
	var sessions []string
	if sid := c.Session(); sid != "" {
		sessions = []string{sid}
	}
	token, err := media.Grant(c, ref.Token, c.Caller(), sessions...)
	if err != nil {
		return ai.Part{}, fmt.Errorf("grant generated media: %w", err)
	}
	return ai.Part{Media: &ai.MediaPart{Token: token, MIME: part.MediaType, Size: ref.Size}}, nil
}
