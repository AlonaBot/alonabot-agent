package migration

import (
	_ "embed"
	"fmt"

	"gorm.io/gorm"
)

const (
	lastUsedModelVersion   = 6
	reasoningLevelsVersion = 7
	memorySourcesVersion   = 8
	settingsTable          = "chat_settings"
)

//go:embed legacy/has_column.sql
var hasColumn string

//go:embed legacy/sources.sql
var addSources string

// apply 兼容旧版 AutoMigrate 在建表时已写入后续版本列的数据库。
func apply(tx *gorm.DB, id uint32, script string) error {
	switch id {
	case lastUsedModelVersion:
		return addMissingColumn(tx, settingsTable, "last_used_model", script)
	case reasoningLevelsVersion:
		return addMissingColumn(tx, settingsTable, "reasoning_levels", script)
	case memorySourcesVersion:
		// 版本 8 还要新建两张表并清理旧表，已有 sources 时仍须执行主脚本。
		if err := addMissingColumn(tx, "memory_record", "sources", addSources); err != nil {
			return fmt.Errorf("apply legacy/sources.sql: %w", err)
		}
	}
	return tx.Exec(script).Error
}

// addMissingColumn 只补缺列，保留原表中的额外列和数据。
func addMissingColumn(tx *gorm.DB, table, column, script string) error {
	var exists bool
	if err := tx.Raw(hasColumn, table, column).Row().Scan(&exists); err != nil {
		return fmt.Errorf("check column %s.%s: %w", table, column, err)
	}
	if exists {
		return nil
	}
	return tx.Exec(script).Error
}
