package conversation

import (
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
)

// CompressionFailure 记录上下文压缩原因并回复用户，返回实际回复结果。
func CompressionFailure(c *sdk.ContinuationContext, err error) error {
	slog.Error("Agent could not process conversation context", "error", err)
	return reply.Markdown(c, models.FormatErrorSummary(c, "agent.compression_error", err))
}
