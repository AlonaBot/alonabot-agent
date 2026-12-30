package migration

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// Register 按发布顺序登记升级，历史版本从各自的最后编号继续。
func Register(p *sdk.Plugin) {
	p.OnConfigLoad(config.MigrateModels)
	gormdb.Migrations(p, []gormdb.Migration{
		{ID: 1, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{}, &memory.Image{}, &personas.Persona{})
		}},
		{ID: 2, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.MemoryRecord{})
		}},
		{ID: 3, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&mcp.ManagedMCPServer{})
		}},
		{ID: 4, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&models.ModelCapability{})
		}},
		{ID: 5, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		// 6 在已有 chat_settings 表上补加最近使用的模型列，旧行取空字符串。
		{ID: 6, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		// 7 为已完成迁移 6 的会话补加按模型保存的思考等级。
		{ID: 7, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		{ID: 8, Up: func(ctx context.Context, tx *gorm.DB) error {
			if err := tx.WithContext(ctx).AutoMigrate(&memory.BusyPreference{}, &memory.MemoryRecord{}, &turn.Interruption{}); err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec("DROP TABLE IF EXISTS model_usage").Error; err != nil {
				return err
			}
			return tx.WithContext(ctx).Exec("DROP TABLE IF EXISTS conversation_record").Error
		}},
	})
}
