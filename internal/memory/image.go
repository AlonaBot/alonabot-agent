package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	mediaapi "github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

const (
	imageBatchSize = 3
	// 允许多留一个原图批次，将历史图片的估算开销限制在原批次的两倍。
	imageOverflow = imageBatchSize
	// ImagePlaceholder 标记未向当前模型提供原图的位置。
	ImagePlaceholder = "[image]"
)

// Image 保留模型可用的图片内容及其归属信息，GIF 入站时统一转换为 PNG。
type Image struct {
	Session string `gorm:"primaryKey;autoIncrement:false"`
	Number  uint64 `gorm:"primaryKey;autoIncrement:false"`
	Seq     uint64 // 所属 Core user 条目的序号，避免本地写入失败后复用编号串图。
	MIME    string
	Bytes   []byte
}

// CompactImages 在会话锁内清理检查点覆盖的原图，剩余历史只保留最近一批。
func CompactImages(ctx context.Context, db *gorm.DB, session string, count, covered uint64, images map[uint64]Image) error {
	boundary := max(count, imageBatchSize) - imageBatchSize
	if err := db.WithContext(ctx).Where("session = ? AND (seq <= ? OR number <= ?)", session, covered, boundary).Delete(&Image{}).Error; err != nil {
		return fmt.Errorf("compact conversation images: %w", err)
	}
	for number, image := range images {
		if image.Seq <= covered || number <= boundary {
			delete(images, number)
		}
	}
	return nil
}

// PrependImages 在正文之前保留指定数量的图片占位行。
func PrependImages(text string, count int) string {
	return strings.Repeat(ImagePlaceholder+"\n", count) + text
}

// ReadImage 读取并识别入站图片，将 GIF 合成为单张 PNG；读取或转换失败时返回原因。
func ReadImage(ctx context.Context, source message.MediaSource) (provider.Image, error) {
	// 1. 核对入站媒体读取权限并完整读取内容。
	incoming := source.Incoming
	if incoming == nil {
		return provider.Image{}, fmt.Errorf("image source has no incoming media")
	}

	if incoming.Readability != message.Readable {
		return provider.Image{}, fmt.Errorf("image is not readable: %d", incoming.Readability)
	}
	return ReadTokenImage(ctx, source, incoming.MIME)
}

// ReadTokenImage 读取已授权的媒体，统一规范化入站和插件图片。
func ReadTokenImage(ctx context.Context, source message.MediaSource, declared string) (provider.Image, error) {
	// 完整读取并关闭媒体流。
	reader, err := mediaapi.Open(ctx, source)
	if err != nil {
		return provider.Image{}, err
	}
	content, readErr := io.ReadAll(reader)
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return provider.Image{}, err
	}
	return decodeImage(content, declared)
}

// decodeImage 识别图片类型并规范化内容，空内容和不支持的类型返回错误。
func decodeImage(content []byte, declared string) (provider.Image, error) {
	if len(content) == 0 {
		return provider.Image{}, fmt.Errorf("image is empty")
	}

	// 1. 规范化声明，优先采用可识别的字节头，修正缺失或误报的 MIME。
	mediaType, _, parseError := mime.ParseMediaType(declared)
	if detected := http.DetectContentType(content); supportedImageMIME(detected) {
		mediaType = detected
	} else if declared != "" && parseError != nil {
		return provider.Image{}, fmt.Errorf("parse image MIME %q: %w", declared, parseError)
	}
	if !supportedImageMIME(mediaType) {
		return provider.Image{}, fmt.Errorf("unsupported image MIME: %q", declared)
	}

	// 2. 每张 GIF 转换为一张 PNG，保持图片编号与附件路径的一一对应。
	return normalizeImage(mediaType, content)
}

// normalizeImage 将 GIF 转换为 PNG，其余已支持的格式保留原始字节。
func normalizeImage(mediaType string, content []byte) (provider.Image, error) {
	if mediaType == provider.ImageGIF {
		converted, legend, err := gifPNG(content)
		if err != nil {
			return provider.Image{}, fmt.Errorf("convert gif image: %w", err)
		}
		return provider.Image{MediaType: provider.ImagePNG, Data: converted, Legend: legend}, nil
	}
	return provider.Image{MediaType: mediaType, Data: content}, nil
}

// supportedImageMIME 接受当前 Provider 支持的 JPEG、PNG、GIF 和 WebP 媒体类别。
func supportedImageMIME(mime string) bool {
	switch mime {
	case provider.ImageJPEG, provider.ImagePNG, provider.ImageGIF, provider.ImageWebP:
		return true
	default:
		return false
	}
}

// StoredImages 按会话图片编号读取保留批次，保持图片与历史序号的归属。
func StoredImages(ctx context.Context, db *gorm.DB, session string, count uint64) (map[uint64]Image, error) {
	images := make(map[uint64]Image)
	if count == 0 {
		return images, nil
	}

	var rows []Image
	if err := db.WithContext(ctx).Where("session = ?", session).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		images[row.Number] = row
	}
	return images, nil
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

// AppendImages 核对重置代次后追加 Core 历史，再保存图片。调用方须全程持有会话锁，并传入收尾上下文。
// 布尔值表示 Core 历史是否已追加。追加成功后若本地事务失败，同时返回 true 和错误。
func (a *Store) AppendImages(ctx context.Context, db *gorm.DB, session string, generation uint64, user Entry, assistants []Entry, images []provider.Image) (bool, error) {
	var appended bool
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 以最终设置核对 reset 代次，并从最新计数分配连续编号。
		settings, err := a.Settings(ctx, session, tx)
		if err != nil {
			return err
		}
		if settings.ResetGeneration != generation {
			return ErrConversationReset
		}
		for _, image := range images {
			settings.ImageCount++
			if image.Legend != "" {
				if user.ImageLegends == nil {
					user.ImageLegends = make(map[uint64]string)
				}
				user.ImageLegends[settings.ImageCount] = image.Legend
			}
			user.Images = append(user.Images, settings.ImageCount)
		}

		encoded, err := json.Marshal(user)
		if err != nil {
			return fmt.Errorf("encode user conversation entry: %w", err)
		}

		// 2. 先取得 Core 序号；后续本地失败保留已追加的文字历史。
		entries := []json.RawMessage{encoded}
		for _, assistant := range assistants {
			entry, err := json.Marshal(assistant)
			if err != nil {
				return fmt.Errorf("encode assistant conversation entry: %w", err)
			}
			entries = append(entries, entry)
		}
		last, err := conversationapi.Append(ctx, session, entries...)
		if err != nil {
			return err
		}
		appended = true

		// 3. 超过两批时只保留最近一批，按实际保存的编号淘汰，允许编号中间有空缺。
		if len(images) == 0 {
			return nil
		}
		var numbers []uint64
		if err := tx.Model(&Image{}).Where("session = ?", session).Order("number").Pluck("number", &numbers).Error; err != nil {
			return err
		}
		start := 0
		if len(numbers)+len(images) > imageBatchSize+imageOverflow {
			numbers = append(numbers, user.Images...)
			boundary := numbers[len(numbers)-imageBatchSize]
			if err := tx.Where("session = ? AND number < ?", session, boundary).Delete(&Image{}).Error; err != nil {
				return err
			}
			start = max(0, len(images)-imageBatchSize)
		}
		for i := start; i < len(images); i++ {
			image := images[i]
			// user 先于所有 assistants 追加，从最后条目的序号回推图片所属条目。
			row := Image{Session: session, Number: user.Images[i], Seq: last - uint64(len(assistants)), MIME: image.MediaType, Bytes: image.Data}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return tx.Save(&settings).Error
	})
	if err != nil && appended {
		slog.Warn(fmt.Sprintf("Agent saved conversation %q but could not persist images: %s", session, provider.SanitizeErrorSummary(err.Error())), "session", session, "error", err)
	}
	return appended, err
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (Image) TableName() string { return "conversation_images" }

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
