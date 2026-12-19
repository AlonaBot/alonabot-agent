package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// imageRestorer 为整轮缓存转述，每次尝试按实际模型恢复原图或转述，包括钩子替换后的消息。
func (a *Engine) imageRestorer(ctx context.Context, db *gorm.DB, captionModel *agentconfig.Model, images []provider.Image, paths []string) func(*agentconfig.Model, *provider.Message) *string {
	var caption *string
	return func(model *agentconfig.Model, current *provider.Message) *string {
		if model.AcceptsImages() {
			current.Images = images
			return nil
		}
		if captionModel == nil || len(images) == 0 {
			return nil
		}
		if caption == nil {
			caption = new(a.captionImages(ctx, db, captionModel, "", images, paths))
		}
		current.Content = *caption + current.Content
		return caption
	}
}

// captionImages 按输入顺序转述图片并记录来源，单图失败时保留图片占位。
func (a *Engine) captionImages(c context.Context, db *gorm.DB, model *agentconfig.Model, text string, images []provider.Image, paths []string) string {
	var content strings.Builder
	for index, image := range images {
		if len(paths) > 0 {
			fmt.Fprintf(&content, "[source: %s]\n", paths[index])
		}
		if c.Err() != nil {
			break
		}
		text, err := a.describeImage(c, db, model, image)
		if err != nil {
			slog.Warn("image caption request failed", "model", model.Name, "reason", agentconfig.ProviderErrorCategory(err))
			content.WriteString(agentmemory.ImagePlaceholder + "\n")
			continue
		}
		content.WriteString(text)
	}
	content.WriteString(text)
	return content.String()
}

// describeImage 请求单张图片转述，空响应和上游失败交给调用路径处理。
func (a *Engine) describeImage(c context.Context, db *gorm.DB, model *agentconfig.Model, image provider.Image) (string, error) {
	request := provider.Request{Model: model.Model, MaxTokens: model.MaxOutputTokens, Messages: []provider.Message{{Role: provider.RoleUser, Content: a.Configuration.ImageCaptionPrompt, Images: []provider.Image{image}}}}
	var description strings.Builder
	started := time.Now()
	slog.Info(fmt.Sprintf("Agent is requesting image caption model %s", model.Name), "model", model.Name)
	stream := a.Configuration.RetryStream(c, model, false, nil, nil, nil)
	_, result, err := stream(request, func(event provider.Event) error {
		description.WriteString(event.Text)
		return c.Err()
	})
	if err == nil {
		if usageErr := agentconfig.RecordUsage(c, db, model.Name, time.Now(), result.Usage); usageErr != nil {
			slog.Warn("could not record model usage", "model", model.Name, "error", usageErr)
		}
	}
	if err == nil && strings.TrimSpace(description.String()) == "" {
		err = errors.New("provider returned no image description")
	}
	if err != nil {
		return "", fmt.Errorf("caption image with %s: %w", model.Name, err)
	}
	fields := []any{"model", model.Name, "duration_ms", time.Since(started).Milliseconds()}
	if result.Usage != nil {
		fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
	}
	slog.Info(fmt.Sprintf("Agent image caption model %s completed in %s", model.Name, time.Since(started).Round(time.Millisecond)), fields...)
	return "[image: " + agentmessaging.EscapeSelfMarker(description.String()) + "]\n", nil
}
