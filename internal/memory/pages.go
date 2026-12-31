package memory

import (
	"context"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"gorm.io/gorm"
)

// ListRecords 按目标与作用域稳定排序，空记录保留空数组。
func (*Store) ListRecords(ctx context.Context) ([]MemoryRecord, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, err
	}
	records := []MemoryRecord{}
	if err := db.WithContext(ctx).Order("target, scope, instance").Find(&records).Error; err != nil {
		return nil, err
	}
	for i := range records {
		if records[i].Entries == nil {
			records[i].Entries = []string{}
		}
	}
	return records, nil
}

// CreateRecord 拒绝覆盖已有内容，忽略输入中的空白条目。
func (*Store) CreateRecord(ctx context.Context, scope MemoryRecord, entries []string) (MemoryRecord, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return MemoryRecord{}, err
	}
	db = db.WithContext(ctx)
	existing, err := readMemory(db, scope)
	if err != nil {
		return MemoryRecord{}, err
	}
	if len(existing.Entries) > 0 {
		return MemoryRecord{}, errcode.AlreadyExists.New("memory record already exists")
	}
	operations := make([]Operation, 0, len(entries))
	for _, text := range entries {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			operations = append(operations, Operation{Target: scope.Target, Op: memoryAdd, Text: trimmed})
		}
	}
	if len(operations) == 0 {
		return MemoryRecord{}, errcode.InvalidArgument.New("at least one non-empty entry is required")
	}
	return applyRecord(db, scope, operations)
}

// PatchRecord 将管理页的一批操作提交到同一作用域。
func (*Store) PatchRecord(ctx context.Context, scope MemoryRecord, operations []Operation) (MemoryRecord, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return MemoryRecord{}, err
	}
	return applyRecord(db.WithContext(ctx), scope, operations)
}

// applyRecord 复用记忆工具的事务与长度限制，提交后读取实际保存的记录。
func applyRecord(db *gorm.DB, scope MemoryRecord, operations []Operation) (MemoryRecord, error) {
	if err := updateMemory(db, map[string]MemoryRecord{scope.Target: scope}, operations, ""); err != nil {
		return MemoryRecord{}, err
	}
	record, err := readMemory(db, scope)
	if record.Entries == nil {
		record.Entries = []string{}
	}
	return record, err
}

// DeleteRecord 按完整作用域移除记忆，重复删除仍成功。
func (*Store) DeleteRecord(ctx context.Context, scope MemoryRecord) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Delete(&scope).Error
}
