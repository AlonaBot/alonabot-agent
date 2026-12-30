package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// CheckpointCategory 标记 Core 历史中的压缩检查点。
const CheckpointCategory = "context_compaction"

// PublishCheckpoint 与重置和历史追加共用会话锁。同模式已有更远的检查点时跳过，追加后图片清理失败时同时返回 true 和错误。
func (a *Store) PublishCheckpoint(ctx context.Context, db *gorm.DB, session string, generation uint64, checkpoint Checkpoint, summary string, images map[uint64]Image) (bool, error) {
	// 1. 加锁并核对读取历史时的重置代次。
	lock := a.SessionLock(session)
	lock.Lock()
	defer lock.Unlock()
	settings, err := a.generationSettings(ctx, session, db, generation)
	if err != nil {
		return false, err
	}

	// 2. 与锁内重新读取的历史比较，避免覆盖更新的检查点。
	entries, err := a.ReadConversation(ctx, session)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 || entries[len(entries)-1].Seq < checkpoint.ThroughSequence {
		return false, errors.New("conversation history was cleared during compression")
	}
	for _, entry := range entries {
		if entry.Category == CheckpointCategory && entry.Compression != nil && entry.Compression.Mode == checkpoint.Mode && entry.Compression.ThroughSequence > checkpoint.ThroughSequence {
			return false, nil // 更晚的轮次已发布覆盖范围更大的检查点。
		}
	}

	// 3. 先追加检查点，再清理被覆盖的图片。
	entry, err := json.Marshal(Entry{Role: provider.RoleUser, Category: CheckpointCategory, Content: summary, Compression: &checkpoint})
	if err != nil {
		return false, fmt.Errorf("encode compression checkpoint: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := conversation.Append(ctx, session, entry); err != nil {
		return false, fmt.Errorf("append compression checkpoint: %w", err)
	}
	return true, CompactImages(ctx, db, session, settings.ImageCount, checkpoint.ThroughSequence, images)
}
