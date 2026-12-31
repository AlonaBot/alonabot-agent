package conversation

import (
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// modelInput 保留钩子修改后的输入及最近一次候选模型实际使用的图片转述。
type modelInput struct {
	current func(provider.Request) []provider.Message
	prepare func(*models.Model, provider.Request, string) (provider.Request, error)
	caption *string
}

// prepareInput 每次模型尝试按实际能力恢复原图、转述或占位，重试时从原始输入重新构造。
func (a *Responses) prepareInput(ctx service.Context, run *turn.Run, h *agenthooks.Run, saved *turn.History, runInput llm.Request, plainText string, compression *agentcompression.Context) *modelInput {
	view := &modelInput{}
	input, header := saved.Input, saved.Header
	incoming := input.Images
	var messages []provider.Message
	for _, m := range runInput.Messages {
		messages = append(messages, provider.Message{Role: string(m.Role), Content: m.Text()})
	}

	userIndex := -1
	for i := range messages {
		if messages[i].Role != provider.RoleUser {
			continue
		}
		userIndex = i
		messages[i].Inline = input.Inline
		h.Inputs[0].Content = runInput.Messages[i].Content
		messages[i].Content = header + messages[i].Content
		plainText = header + plainText
		if h.MessagesPatched && (len(incoming) > 0 || len(input.Inline) > 0) {
			plainText = messages[i].Content
		}
		break
	}

	captionModel := service.Models(ctx).Model(ctx.Config().String(agentconfig.ImageCaptionModelKey))
	h.ImagesRequired = len(incoming) > 0 && captionModel == nil
	restore := a.Media.ImageRestorer(h.Records.Context(ctx.Call), captionModel, ctx.Config().String(agentconfig.ImageCaptionPromptKey), incoming, input.ImagePaths)

	compression.Compressing = run.Compressing
	h.Prepared = run.Prepared
	h.OrderInput = input.Order
	h.RestoreImages = func(model *models.Model, current *provider.Message) {
		run.SetVision(model.AcceptsImages())
		view.caption = restore(model, current)
	}
	view.current = func(request provider.Request) []provider.Message {
		return append(agentcompression.CloneMessages(messages), request.Messages...)
	}
	view.prepare = func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		suffix := agentcompression.CloneMessages(messages)
		replace := userIndex >= 0 && (!h.MessagesPatched || len(incoming) > 0 || len(input.Inline) > 0)
		if replace || run.Caller() == "" {
			current := provider.Message{Role: provider.RoleUser, Content: plainText, Inline: input.Inline}
			h.RestoreImages(model, &current)
			if model.AcceptsImages() {
				current.Content = agentmemory.ImageLegend(plainText, input.ImagePaths, attachedImages(len(incoming)))
			} else if view.caption == nil {
				current.Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), input.ImagePaths, make([]bool, len(incoming)))
			}
			if replace {
				input.Order(&current, runInput.Messages[userIndex].Content)
				suffix[userIndex] = current
			}
		}
		return compression.Prepare(model, []provider.Message{{Role: provider.RoleSystem, Content: system}}, suffix, request, false)
	}

	return view
}

// attachedImages 标记本次请求可附带的图片位置，供图例说明原图是否已提供。
func attachedImages(count int) []bool {
	attached := make([]bool, count)
	for index := range attached {
		attached[index] = true
	}
	return attached
}
