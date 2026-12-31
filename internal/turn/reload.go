package turn

import (
	"context"
	"errors"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/i18n"
	"github.com/AlonaBot/AlonaBot/sdk/send"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// Interruption 只保存重载收尾所需的事实。正文仅保留平台已确认的部分。
type Interruption struct {
	RunID                               string `gorm:"primaryKey"`
	Session, Instance, SID              string
	Generation                          uint64
	Input                               memory.Entry     `gorm:"serializer:json;type:text"`
	Assistants                          []memory.Entry   `gorm:"serializer:json;type:text"`
	Images                              []provider.Image `gorm:"serializer:json;type:text"`
	Delivered, RanTools, HistoryWritten bool
}

// Store 使用仍可用的受管连接保存中断记录，停止期间不调用 Core。
func (p *Interruption) Store(ctx context.Context, round *messaging.Round) error {
	p.RanTools = round.RanTools()
	round.RecordOutcome("Agent reload interrupted the turn", p.Delivered)
	p.Assistants = round.History
	db, err := gormdb.Open(ctx)
	if err == nil {
		err = db.WithContext(ctx).Create(p).Error
	}
	if err != nil {
		slog.Error("Agent could not store an interrupted turn", "run", p.RunID, "error", err)
	}
	return err
}

// Recover 在新实例激活后逐轮补写，单轮失败留待下次启动，其他会话继续处理。
func (s Submissions) Recover(ctx context.Context) {
	var pending []Interruption
	db, err := gormdb.Open(ctx)
	if err == nil {
		db = db.WithContext(ctx)
		err = db.Order("rowid").Find(&pending).Error
	}
	if err != nil {
		slog.Error("Agent could not read interrupted turns", "error", err)
		return
	}
	for i := range pending {
		p := &pending[i]
		if _, err := s.Executor.Execute(ctx, flow.Request{Restore: func() error { return s.restore(ctx, db, p) }}); err != nil {
			slog.Error("Agent could not finish an interrupted turn", "run", p.RunID, "instance", p.Instance, "error", err)
		}
	}
}

// restore 与重置共用会话锁。先记下 Core 已确认的追加，通知失败后只补通知。
func (s *Service) restore(ctx context.Context, db *gorm.DB, p *Interruption) error {
	lock := s.memory.SessionLock(p.Session)
	lock.Lock()
	defer lock.Unlock()
	if p.HistoryWritten {
		settings, err := s.memory.Settings(ctx, p.Session, db)
		if err != nil {
			return err
		}
		if settings.ResetGeneration != p.Generation {
			return db.Delete(p).Error
		}
	} else {
		written, err := s.memory.AppendImages(ctx, db, p.Session, p.Generation, p.Input, p.Assistants, p.Images)
		if errors.Is(err, memory.ErrConversationReset) {
			return db.Delete(p).Error
		}
		if written {
			err = errors.Join(err, db.Model(p).Update("history_written", true).Error)
		}
		if err != nil {
			return err
		}
	}
	if !p.Delivered {
		text := messaging.FailureNotice(ctx, i18n.T(ctx, "agent.reload_interrupted"), p.RanTools)
		if err := send.Text(ctx, p.SID, text); err != nil {
			return err
		}
	}
	return db.Delete(p).Error
}
