package agent

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/provider"
	"gorm.io/gorm"
)

// captionImages 按原顺序输出描述与来源路径，转述失败的图片保留占位。
func (a *component) captionImages(c *sdk.ContinuationContext, db *gorm.DB, model *configuredModel, text string, images []provider.Image, paths []string) string {
	var content strings.Builder
	for index, image := range images {
		if len(paths) > 0 {
			fmt.Fprintf(&content, "[source: %s]\n", paths[index])
		}
		if c.Err() != nil {
			break
		}
		request := provider.Request{MaxTokens: model.maxTokens, Messages: []provider.Message{{Role: roleUser, Content: a.config.imageCaptionPrompt, Images: []provider.Image{image}}}}
		var description strings.Builder
		started := time.Now()
		c.Logger().InfoContext(c, fmt.Sprintf("Agent is requesting image caption model %s", model.name), "model", model.name)
		result, err := model.client.Stream(c, request, func(event provider.Event) error {
			description.WriteString(event.Text)
			return c.Err()
		})
		if err == nil {
			// 转述失败时图片仍以占位继续对话，用量写入失败只记日志。
			if usageErr := recordUsage(c, db, model.name, time.Now(), result.Usage); usageErr != nil {
				c.Logger().WarnContext(c, "could not record model usage", "model", model.name, "error", usageErr)
			}
		}
		if err == nil && strings.TrimSpace(description.String()) == "" {
			err = errors.New("provider returned no image description")
		}
		if err != nil {
			c.Logger().WarnContext(c, "image caption request failed", "model", model.name, "error", err)
			content.WriteString(imagePlaceholder + "\n")
			continue
		}
		fields := []any{"model", model.name, "duration_ms", time.Since(started).Milliseconds()}
		if result.Usage != nil {
			fields = append(fields, "input_tokens", result.Usage.InputTokens, "output_tokens", result.Usage.OutputTokens)
		}
		c.Logger().InfoContext(c, fmt.Sprintf("Agent image caption model %s completed in %s", model.name, time.Since(started).Round(time.Millisecond)), fields...)
		content.WriteString("[image: " + description.String() + "]\n")
	}
	content.WriteString(text)
	return content.String()
}
