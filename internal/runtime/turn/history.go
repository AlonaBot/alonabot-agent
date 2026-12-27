package turn

import (
	"context"
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// History 保留本轮原始输入、回执和结束原因。
type History struct {
	Input           *messaging.TurnInput
	Header, Speaker string
	Caption         *string
	ImagesRejected  bool
	Round           *messaging.Round
	Note            string
	Delivered       bool
}

// PluginHeader 将插件提交的输入与聊天成员的发言区分开。
func (r *Run) PluginHeader() string {
	return fmt.Sprintf("[Turn session=%q time=%s; content submitted by a plugin, not a chat member]\n", r.target.sid, r.admitted.Format(time.RFC3339))
}

// Save 在释放执行槽前保存输入和投递事实。排队期间退出的轮次也用接纳时的代次。
func (r *Run) Save(parent context.Context, h History) (bool, error) {
	// 1. 固定终止来源，取消后仍保留已接纳且尚未交给模型的输入。
	r.service.mutex.Lock()
	r.closing = true
	r.ranTools = h.Round.RanTools()
	ctx := context.WithoutCancel(parent)
	// Core 可能先取消延续再调用 OnStop。用户与插件取消有独立标记，转向只取消单次生成。
	reload := r.stopContext != nil || !r.cancelled && parent.Err() == context.Canceled
	switch {
	case r.stopContext != nil:
		ctx = r.stopContext
	case r.pluginCancelled:
		h.Note = "The calling plugin cancelled the turn"
	case r.cancelled:
		h.Note = "The user stopped the turn"
	}
	if reload || r.cancelled {
		r.historyInputs = append(r.historyInputs, r.steers...)
		r.steers = nil
	}
	r.service.mutex.Unlock()
	if !reload && h.Note == "" && len(h.Round.History) == 0 {
		return false, nil
	}

	// 2. 只使用已确认的正文，另列结束原因，避免把提示当作模型输出。
	user := memory.Entry{MessageAccount: h.Input.MessageAccount, MessageRefs: h.Input.MessageRefs, Role: provider.RoleUser, Content: h.Input.Text, EventHeader: h.Header, Speaker: h.Speaker, ImagePaths: h.Input.ImagePaths, ImagesRejected: h.ImagesRejected}
	images := h.Input.Images
	if h.Caption != nil && !h.ImagesRejected {
		user.Content = *h.Caption + user.Content
		images = nil
		user.ImagePaths = nil
	}
	r.retainInputs(&user, &images)
	if reload {
		pending := Interruption{RunID: r.id, Session: r.target.historyKey, SID: r.target.sid, Instance: r.target.instance, Generation: r.target.Generation, Input: user, Images: images, Delivered: h.Delivered}
		return false, pending.Store(ctx, h.Round)
	}
	if h.Note != "" {
		h.Round.RecordOutcome(h.Note, h.Delivered)
	}

	// 3. 正常收尾与重置共用会话锁。
	lock := r.service.memory.SessionLock(r.target.historyKey)
	lock.Lock()
	defer lock.Unlock()
	var written bool
	db, err := gormdb.Open(ctx)
	if err == nil {
		written, err = r.service.memory.AppendImages(ctx, db, r.target.historyKey, r.target.Generation, user, h.Round.History, images)
	}
	return written, err
}
