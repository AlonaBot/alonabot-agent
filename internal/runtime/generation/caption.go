package generation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// DescribeImage 请求单张图片转述，空响应和上游失败交给调用路径处理。
func (a *Service) DescribeImage(c context.Context, db *gorm.DB, model *models.Model, image provider.Image) (string, error) {
	request := provider.Request{Model: model.Model, MaxTokens: model.MaxOutputTokens, Messages: []provider.Message{{Role: provider.RoleUser, Content: a.Configuration.ImageCaptionPrompt, Images: []provider.Image{image}}}}
	var description strings.Builder
	started := time.Now()
	slog.Info(fmt.Sprintf("Agent is requesting image caption model %s", model.Name), "model", model.Name)
	stream := a.Models.RetryStream(c, model, false, nil, nil, nil)
	_, result, err := stream(request, func(event provider.Event) error {
		description.WriteString(event.Text)
		return c.Err()
	})
	if err == nil {
		if usageErr := models.RecordUsage(c, db, model.Name, time.Now(), result.Usage); usageErr != nil {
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
		fields = result.Usage.AppendUsage(fields)
	}
	slog.Info(fmt.Sprintf("Agent image caption model %s completed in %s", model.Name, time.Since(started).Round(time.Millisecond)), fields...)
	return "[image: " + agentmessaging.EscapeSelfMarker(description.String()) + "]\n", nil
}
