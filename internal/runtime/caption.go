package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// imageRestorer 为整轮缓存转述，每次尝试按实际模型恢复原图或转述，包括钩子替换后的消息。
func (a *Engine) imageRestorer(ctx context.Context, captionModel *models.Model, captionPrompt string, images []provider.Image, paths []string) func(*models.Model, *provider.Message) *string {
	var caption *string
	return func(model *models.Model, current *provider.Message) *string {
		if model.AcceptsImages() {
			current.Images = images
			return nil
		}
		if captionModel == nil || len(images) == 0 {
			return nil
		}
		if caption == nil {
			caption = new(a.captionImages(ctx, captionModel, captionPrompt, "", images, paths))
		}
		current.Content = *caption + current.Content
		return caption
	}
}

// captionImages 按输入顺序转述图片并记录来源，单图失败时保留图片占位。
func (a *Engine) captionImages(c context.Context, model *models.Model, prompt, text string, images []provider.Image, paths []string) string {
	var content strings.Builder
	for index, image := range images {
		if len(paths) > 0 {
			fmt.Fprintf(&content, "[source: %s]\n", paths[index])
		}
		if c.Err() != nil {
			break
		}
		text, err := a.generation().DescribeImage(c, model, prompt, image)
		if err != nil {
			slog.Warn(fmt.Sprintf("Image %d caption failed with %s/%s: %s", index+1, model.Provider.Name, model.Name, models.ProviderErrorCategory(err)), "model", model.Name, "reason", models.ProviderErrorCategory(err))
			content.WriteString(agentmemory.ImagePlaceholder + "\n")
			continue
		}
		content.WriteString(text)
	}
	content.WriteString(text)
	return content.String()
}
