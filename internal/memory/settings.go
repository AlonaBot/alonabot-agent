package memory

import (
	"context"
	"fmt"
	"hash/crc32"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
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
	ArchiveSince    time.Time         // 本会话最近一次重置后的群聊归档消息起点。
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

		// 与 reset 共用会话锁，并且只写思考等级列，不覆盖并发更新的代次、归档起点和图片计数。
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

// ResetConversation 在会话锁内递增代次并清空 Core 历史、目录与图片，阻止旧轮次重新追加。
func (a *Store) ResetConversation(c *sdk.CommandContext, session string, cancelOld func(context.Context, string, uint64)) error {
	lock := a.SessionLock(session)
	lock.Lock()
	defer lock.Unlock()
	// 与轮次最终的代次核对和追加共用锁，清空后旧轮次只能跳过追加。
	var generation uint64
	if err := a.updateSettingsFor(c, session, func(s *Settings) {
		s.ResetGeneration++
		generation = s.ResetGeneration
		s.ArchiveSince = time.Now().UTC()
	}); err != nil {
		return err
	}
	cancelOld(c, session, generation)
	if err := conversationapi.Clear(c, session); err != nil {
		return err
	}
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	return db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&Record{Key: session}).Error; err != nil {
			return err
		}
		if err := tx.Where("session = ?", session).Delete(&Image{}).Error; err != nil {
			return err
		}
		return tx.Model(&Settings{}).Where("session = ?", session).Update("image_count", 0).Error
	})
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
