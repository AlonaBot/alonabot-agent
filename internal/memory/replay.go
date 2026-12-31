package memory

import (
	"fmt"
	"log/slog"
	"mime"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// PrependImages 在正文之前保留指定数量的图片占位行。
func PrependImages(text string, count int) string {
	return strings.Repeat(ImagePlaceholder+"\n", count) + text
}

// ReplayEntry 单独重放工具记录和富消息回执，保留原始正文与图片的角色。
func ReplayEntry(entry Entry, images map[uint64]Image, enabled bool) []provider.Message {
	records := ToolCallSummary(entry.ToolCalls)
	result := provider.Message{Role: entry.Role, Content: entry.ModelText()}
	switch entry.Category {
	case EditCategory:
		records = fmt.Sprintf("\n[Edited] message_refs=%q\n%s", entry.MessageRefs, result.Content) + records
		result.Content = ""
	case RichCategory:
		records = "\n[Message delivery] " + result.Content + records
		result.Content = ""
	default:
		if entry.Role == provider.RoleAssistant && len(entry.MessageRefs) > 0 {
			records = fmt.Sprintf("\n[Message delivery] message_refs=%q", entry.MessageRefs) + records
		}
	}
	if len(entry.DeletedRefs) > 0 {
		records += fmt.Sprintf("\n[Deleted] message_refs=%q", entry.DeletedRefs)
	}
	if entry.EventHeader != "" {
		result.Content = entry.EventHeader + result.Content + "\n[End of external history message]"
	}
	attached := make([]bool, len(entry.Images))

	if entry.ImagesRejected {
		result.Content = "[Images omitted because the previous request was too large. Do not claim to have seen them.]\n" + result.Content
	}
	for index, number := range entry.Images {
		image, ok := images[number]
		if enabled && !entry.ImagesRejected && ok && image.Seq == entry.Seq {
			// 旧版历史可能保存原始 GIF；回放转换失败时沿用图片不可用语义并记录原因。
			mediaType, _, err := mime.ParseMediaType(image.MIME)
			var attachment provider.Image
			if err == nil {
				attachment, err = normalizeImage(mediaType, image.Bytes)
			}
			if err == nil {
				if mediaType == provider.ImagePNG {
					attachment.Legend = entry.ImageLegends[number]
				}
				result.Images = append(result.Images, attachment)
				attached[index] = true
				continue
			}
			slog.Warn(fmt.Sprintf("Agent could not prepare historical image %d for session %q: %s", number, image.Session, provider.SanitizeErrorSummary(err.Error())), "session", image.Session, "number", number, "error", err)
		}
		result.Content = PrependImages(result.Content, 1)
	}

	result.Content = ImageLegend(result.Content, entry.ImagePaths, attached)
	var messages []provider.Message
	if result.Content != "" || len(result.Images) > 0 {
		messages = append(messages, result)
	}
	if records != "" {
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: toolRecordHeader + records})
	}
	return messages
}

// ImageLegend 把本次请求的图片顺序映射到原输入节点路径，失效图片仍保留来源。
func ImageLegend(text string, paths []string, attached []bool) string {
	if len(paths) == 0 {
		return text
	}
	var out strings.Builder
	out.WriteString(text)
	out.WriteString("\n[attachments]\n")
	number := 0
	for index, path := range paths {
		if attached[index] {
			number++
			fmt.Fprintf(&out, "image %d: %s\n", number, path)
		} else {
			fmt.Fprintf(&out, "image unavailable: %s\n", path)
		}
	}
	return out.String()
}
