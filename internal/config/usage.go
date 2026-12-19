package config

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UsageEnabled 按当前 Profile 决定是否开放本人用量查询。
func UsageEnabled(values config.Config) bool { return values.Bool("usage_enabled") }

// ModelUsage 按模型和本地日期累计输入输出 token。
type ModelUsage struct {
	Model        string `gorm:"primaryKey" json:"model"`
	Date         string `gorm:"primaryKey" json:"-"` // Agent 本地日期，YYYY-MM-DD。
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (ModelUsage) TableName() string { return "model_usage" }

// RecordUsage 将本次非负用量原子累加到模型当日记录；缺少用量时保持原记录。
func RecordUsage(ctx context.Context, db *gorm.DB, model string, at time.Time, usage *provider.Usage) error {
	if usage == nil {
		return nil
	}
	var input, output int
	if usage.InputTokens != nil {
		input = *usage.InputTokens
	}
	if usage.OutputTokens != nil {
		output = *usage.OutputTokens
	}
	if input < 0 || output < 0 {
		return errors.New("provider token usage must be non-negative")
	}
	row := ModelUsage{Model: model, Date: at.Local().Format(time.DateOnly), InputTokens: int64(input), OutputTokens: int64(output)}
	// 同一条 upsert 完成累加，避免并发请求读到相同基数。
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{DoUpdates: clause.Assignments(map[string]any{
		"input_tokens":  gorm.Expr("input_tokens + excluded.input_tokens"),
		"output_tokens": gorm.Expr("output_tokens + excluded.output_tokens"),
	})}).Create(&row).Error; err != nil {
		return fmt.Errorf("record model usage: %w", err)
	}
	return nil
}

// readUsage 按模型名返回指定本地日期的全部用量。
func readUsage(ctx context.Context, db *gorm.DB, at time.Time) ([]ModelUsage, error) {
	rows := []ModelUsage{}
	err := db.WithContext(ctx).Where(&ModelUsage{Date: at.Local().Format(time.DateOnly)}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "model"}}).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read model usage: %w", err)
	}
	return rows, nil
}

// ErrModelUsage 标识模型已生成结果后用量记录失败。
var ErrModelUsage = errcode.Internal.New("could not record model usage")
