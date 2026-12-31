package memory

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SessionLockCount 固定会话互斥锁分片数，避免随历史数量增长。
const SessionLockCount = 64

// Settings 记录会话重置代次、图片计数、最近使用的模型和思考等级选择，历史追加与 reset 共用会话锁。
type Settings struct {
	Session         string            `gorm:"primaryKey;autoIncrement:false"`
	ReasoningLevels map[string]string `gorm:"serializer:json;type:text"` // 按模型保存的思考等级选择，reset 不清除。
	ResetGeneration uint64            // reset 前开始的轮次按此代次跳过历史追加。
	ImageCount      uint64            `gorm:"not null;default:0"`  // 成功保存的最大图片编号，reset 时归零。
	LastUsedModel   string            `gorm:"not null;default:''"` // 本会话最近一次成功使用的模型配置名。
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (Settings) TableName() string { return "chat_settings" }

// SessionLock 按会话键选取固定分片锁，串行保护 reset 与历史追加。
func (a *Store) SessionLock(session string) *sync.Mutex {
	return &a.sessionLocks[crc32.ChecksumIEEE([]byte(session))%SessionLockCount]
}

// Settings 读取会话运行状态，首次访问时返回零计数和零代次的会话键。
func (a *Store) Settings(ctx context.Context, session string, db *gorm.DB) (Settings, error) {
	var settings Settings
	query := db.WithContext(ctx).Where(clause.Eq{Column: clause.PrimaryColumn, Value: session}).Limit(1).Find(&settings)
	if query.Error != nil {
		return settings, query.Error
	}
	if query.RowsAffected == 0 {
		return Settings{Session: session}, nil
	}
	return settings, nil
}

// generationSettings 在调用方持有会话锁期间核对代次，阻止旧轮次追加历史或检查点。
func (a *Store) generationSettings(ctx context.Context, session string, db *gorm.DB, generation uint64) (Settings, error) {
	settings, err := a.Settings(ctx, session, db)
	if err == nil && settings.ResetGeneration != generation {
		return Settings{}, ErrConversationReset
	}
	return settings, err
}

// RecordUsedModel 保存会话最近一次成功使用的模型名，只改该列并保留同一行的其他设置；空模型名不写入。
func (a *Store) RecordUsedModel(ctx context.Context, db *gorm.DB, session, model string) error {
	if model == "" {
		return nil
	}
	row := Settings{Session: session, LastUsedModel: model}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "session"}},
		DoUpdates: clause.AssignmentColumns([]string{"last_used_model"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("record used model: %w", err)
	}
	return nil
}

// updateSettingsFor 在单个数据库事务内修改并保存指定会话设置。
func (a *Store) updateSettingsFor(c context.Context, session string, update func(*Settings)) error {
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	return db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		settings, err := a.Settings(c, session, tx)
		if err != nil {
			return err
		}
		update(&settings)
		return tx.Save(&settings).Error
	})
}

// ReasoningLevel 返回会话中保存的模型思考等级，保留模型已不再声明的选择。
func (a *Store) ReasoningLevel(ctx context.Context, session, model string) (string, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return "", err
	}
	settings, err := a.Settings(ctx, session, db)
	if err != nil {
		return "", err
	}
	return settings.ReasoningLevels[model], nil
}

// SetReasoningLevel 保存指定模型在本会话的思考等级，空等级清除选择并恢复模型默认。
func (a *Store) SetReasoningLevel(c context.Context, session, model, level string) error {
	lock := a.SessionLock(session)
	lock.Lock()
	defer lock.Unlock()

	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	return db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		settings, err := a.Settings(c, session, tx)
		if err != nil {
			return err
		}
		if level == "" {
			delete(settings.ReasoningLevels, model)
		} else {
			if settings.ReasoningLevels == nil {
				settings.ReasoningLevels = map[string]string{}
			}
			settings.ReasoningLevels[model] = level
		}

		// 与 reset 共用会话锁，并且只写思考等级列，不覆盖并发更新的代次和图片计数。
		update := tx.Model(&Settings{}).Where(clause.Eq{Column: clause.PrimaryColumn, Value: session}).Select("ReasoningLevels").Updates(&Settings{ReasoningLevels: settings.ReasoningLevels})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected > 0 {
			return nil
		}
		return tx.Create(&Settings{Session: session, ReasoningLevels: settings.ReasoningLevels}).Error
	})
}

// ResetConversation 在会话锁内递增代次并清空 Core 历史、目录、图片与本地附件，阻止旧轮次重新追加。
func (a *Store) ResetConversation(c context.Context, session string, cancelOld func(context.Context, string, uint64)) error {
	lock := a.SessionLock(session)
	lock.Lock()
	defer lock.Unlock()

	// 1. 先持久化新代次，再通知旧轮次退出。
	var generation uint64
	if err := a.updateSettingsFor(c, session, func(s *Settings) {
		s.ResetGeneration++
		generation = s.ResetGeneration
	}); err != nil {
		return err
	}
	cancelOld(c, session, generation)

	// 2. 清空历史后清理关联的图片和附件，合并本地清理错误。
	if err := conversationapi.Clear(c, session); err != nil {
		return fmt.Errorf("clear conversation: %w", err)
	}
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	err = db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("session = ?", session).Delete(&Image{}).Error; err != nil {
			return err
		}
		return tx.Model(&Settings{}).Where("session = ?", session).Update("image_count", 0).Error
	})
	if removeErr := removeAttachments(c, session); removeErr != nil {
		err = errors.Join(err, fmt.Errorf("remove conversation attachments: %w", removeErr))
	}
	return err
}

// Store 拥有固定会话分片锁，串行保护历史追加、重置与管理页清空。
type Store struct{ sessionLocks [SessionLockCount]sync.Mutex }

// ErrConversationReset 标识轮次生成期间会话 reset 已使原代次失效。
var ErrConversationReset = errcode.Cancelled.New("conversation reset during turn")

// BusyPreference 按实际会话和可信用户保存个人忙碌策略，独立于对话重置。
type BusyPreference struct {
	Session string `gorm:"primaryKey"`
	User    string `gorm:"primaryKey"`
	Policy  string
}
