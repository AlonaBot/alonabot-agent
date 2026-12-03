package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	mediaapi "github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/provider"
	"gorm.io/gorm"
)

const (
	imageBatchSize   = 3
	imagePlaceholder = "[image]"
)

// conversationImage 保存会话中单张用户图片的原始字节；Number 是该会话内从 1 递增的图片编号。
type conversationImage struct {
	Session string `gorm:"primaryKey;autoIncrement:false"`
	Number  uint64 `gorm:"primaryKey;autoIncrement:false"`
	Seq     uint64 // 所属 Core user 条目的序号，避免本地写入失败后复用编号串图。
	MIME    string
	Bytes   []byte
}

// imageBoundary 返回会话已有 count 张图片时应清理的编号上界：编号不超过它的图片被删除，
// 保留最近 1 到 imageBatchSize 张。
func imageBoundary(count uint64) uint64 {
	if count == 0 {
		return 0
	}
	return (count - 1) / imageBatchSize * imageBatchSize
}

// prependImages 在 text 前加 count 行图片占位。
func prependImages(text string, count int) string {
	return strings.Repeat(imagePlaceholder+"\n", count) + text
}

// readImage 读取入站图片。媒体不可读、为空或 MIME 不受支持时返回错误；未声明 MIME 时按内容判断。
func readImage(ctx context.Context, source message.MediaSource) (provider.Image, error) {
	incoming := source.Incoming
	if incoming == nil {
		return provider.Image{}, fmt.Errorf("image source has no incoming media")
	}

	if incoming.Readability != message.Readable {
		return provider.Image{}, fmt.Errorf("image is not readable: %d", incoming.Readability)
	}
	if incoming.MIME != "" && !supportedImageMIME(incoming.MIME) {
		return provider.Image{}, fmt.Errorf("unsupported image MIME: %q", incoming.MIME)
	}

	reader, err := mediaapi.Open(ctx, source)
	if err != nil {
		return provider.Image{}, err
	}
	data, readErr := io.ReadAll(reader)
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return provider.Image{}, err
	}
	if len(data) == 0 {
		return provider.Image{}, fmt.Errorf("image is empty")
	}

	mime := incoming.MIME
	if mime == "" {
		// 入站媒体可省略未知 MIME；只在缺少声明时按内容判断。
		mime = http.DetectContentType(data)
		if !supportedImageMIME(mime) {
			return provider.Image{}, fmt.Errorf("unsupported image MIME: %q", mime)
		}
	}
	return provider.Image{MediaType: mime, Data: data}, nil
}

// supportedImageMIME 报告 mime 是否为模型请求接受的 JPEG、PNG、GIF 或 WebP。
func supportedImageMIME(mime string) bool {
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// storedImages 按编号返回会话仍保留的图片，即编号大于 imageBoundary(count) 的行。
func storedImages(ctx context.Context, db *gorm.DB, session string, count uint64) (map[uint64]conversationImage, error) {
	images := make(map[uint64]conversationImage)
	if count == 0 {
		return images, nil
	}

	var rows []conversationImage
	if err := db.WithContext(ctx).Where("session = ? AND number > ?", session, imageBoundary(count)).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		images[row.Number] = row
	}
	return images, nil
}

// replayImages 把历史条目还原为模型消息。enabled 为 true、图片仍保留且属于该条目时附上图片，
// 否则在正文前加一行图片占位；最后追加图片路径说明。
func replayImages(entry conversationEntry, images map[uint64]conversationImage, enabled bool) provider.Message {
	result := provider.Message{Role: entry.Role, Content: entry.Content}
	attached := make([]bool, len(entry.Images))

	for index, number := range entry.Images {
		image, ok := images[number]
		if enabled && ok && image.Seq == entry.seq {
			result.Images = append(result.Images, provider.Image{MediaType: image.MIME, Data: image.Bytes})
			attached[index] = true
		} else {
			result.Content = prependImages(result.Content, 1)
		}
	}

	result.Content = imageLegend(result.Content, entry.ImagePaths, attached)
	return result
}

// appendImages 在会话锁内执行；Core 追加后本地事务失败时，文字历史仍保留。
func (a *component) appendImages(c *sdk.ContinuationContext, db *gorm.DB, generation uint64, user conversationEntry, assistants []conversationEntry, images []provider.Image) (bool, error) {
	session := conversationKey(c)
	// 回复已发给用户，请求取消后历史仍须写入：去掉取消信号，保留 c 携带的插件 Session 身份供会话追加使用。
	ctx := context.WithoutCancel(c)
	var appended bool
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 以最终设置核对 reset 代次，并从最新计数分配连续编号。
		settings, err := a.settings(ctx, session, tx)
		if err != nil {
			return err
		}
		if settings.ResetGeneration != generation {
			return errConversationReset
		}
		for range images {
			settings.ImageCount++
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

		// 3. 写入本轮图片、保存 ImageCount，并删除编号不超过 imageBoundary(ImageCount) 的旧图片；
		// 三者在同一事务中，任一失败整体回滚。本轮没有图片时不写入。
		for i, image := range images {
			// user 先于所有 assistants 追加，从最后条目的序号回推图片所属条目。
			row := conversationImage{Session: session, Number: user.Images[i], Seq: last - uint64(len(assistants)), MIME: image.MediaType, Bytes: image.Data}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		if len(images) == 0 {
			return nil
		}
		if err := tx.Save(&settings).Error; err != nil {
			return err
		}
		return tx.Where("session = ? AND number <= ?", session, imageBoundary(settings.ImageCount)).Delete(&conversationImage{}).Error
	})
	if err != nil && appended {
		c.Logger().WarnContext(c, "image persistence failed after conversation append", "session", session, "error", err)
	}

	if appended {
		// 管理员可能在生成期间清空正文和目录；仍持有会话锁时恢复目录。
		if directoryError := db.WithContext(ctx).Save(&conversationRecord{Key: session}).Error; directoryError != nil {
			err = errors.Join(err, fmt.Errorf("register conversation: %w", directoryError))
		}
	}
	return appended, err
}
