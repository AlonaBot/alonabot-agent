package runtime

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// captionImages 按输入顺序转述图片并记录来源，单图失败时保留图片占位。
func (a *Engine) captionImages(c *sdk.ContinuationContext, db *gorm.DB, model *agentconfig.Model, text string, images []provider.Image, paths []string) string {
	var content strings.Builder
	for index, image := range images {
		if len(paths) > 0 {
			fmt.Fprintf(&content, "[source: %s]\n", paths[index])
		}
		if c.Err() != nil {
			break
		}
		request := provider.Request{Model: model.Model, MaxTokens: model.MaxTokens, Messages: []provider.Message{{Role: provider.RoleUser, Content: a.Configuration.ImageCaptionPrompt, Images: []provider.Image{image}}}}
		var description strings.Builder
		started := time.Now()
		slog.Info(fmt.Sprintf("Agent is requesting image caption model %s", model.Name), "model", model.Name)
		result, err := model.Provider.Strategy.Stream(c, request, func(event provider.Event) error {
			description.WriteString(event.Text)
			return c.Err()
		})
		if err == nil {
			// 转述失败时图片仍以占位继续对话，用量写入失败只记日志。
			if usageErr := agentconfig.RecordUsage(c, db, model.Name, time.Now(), result.Usage); usageErr != nil {
				slog.Warn("could not record model usage", "model", model.Name, "error", usageErr)
			}
		}
		if err == nil && strings.TrimSpace(description.String()) == "" {
			err = errors.New("provider returned no image description")
		}
		if err != nil {
			slog.Warn("image caption request failed", "model", model.Name, "error", err)
			content.WriteString(agentmemory.ImagePlaceholder + "\n")
			continue
		}
		fields := []any{"model", model.Name, "duration_ms", time.Since(started).Milliseconds()}
		if result.Usage != nil {
			fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
		}
		slog.Info(fmt.Sprintf("Agent image caption model %s completed in %s", model.Name, time.Since(started).Round(time.Millisecond)), fields...)
		content.WriteString("[image: " + description.String() + "]\n")
	}
	content.WriteString(text)
	return content.String()
}
