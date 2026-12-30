package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

const (
	imageBatchSize = 3
	// 允许多留一个原图批次，将历史图片的估算开销限制在原批次的两倍。
	imageOverflow = imageBatchSize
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

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (Image) TableName() string { return "conversation_images" }

// StoredImages 按会话图片编号读取保留批次，保持图片与历史序号的归属。
func (*Store) StoredImages(ctx context.Context, db *gorm.DB, session string, count uint64) (map[uint64]Image, error) {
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

// AppendImages 核对重置代次后追加 Core 历史，再保存图片。调用方须全程持有会话锁，并传入收尾上下文。
// 布尔值表示 Core 历史是否已追加。追加成功后若本地事务失败，同时返回 true 和错误。
func (a *Store) AppendImages(ctx context.Context, db *gorm.DB, session string, generation uint64, user Entry, assistants []Entry, images []provider.Image) (bool, error) {
	var appended bool
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 以最终设置核对 reset 代次，并从最新计数分配连续编号。
		settings, err := a.generationSettings(ctx, session, tx, generation)
		if err != nil {
			return err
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
