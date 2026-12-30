package execution

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// beginModel 取走已接纳的追补并登记本次生成，停止后不再认领生成，追补需要替换先前总结。
func (r *State) beginModel(ctx context.Context, request *provider.Request) (bool, error) {
	r.mutex.Lock()
	if !r.Active() {
		r.mutex.Unlock()
		return false, context.Canceled
	}
	inputs := r.steers
	r.steers = nil
	r.transition(modelStarted)
	r.generation, r.cancelGeneration = context.WithCancel(ctx)
	r.mutex.Unlock()
	if len(inputs) > 0 {
		r.regenerations++
		slog.Info(fmt.Sprintf("Agent run %s is regenerating with %d supplemental inputs (regeneration %d)", r.id, len(inputs), r.regenerations), "run", r.id, "regeneration", r.regenerations, "inputs", len(inputs))
	}
	for _, input := range inputs {
		r.round.RememberMessages(input.MessageAccount, input.MessageRefs)
		r.round.AddAttachments(input.Attachments)
		current := provider.Message{Role: provider.RoleUser, Content: input.Text, Images: input.Images, Inline: input.Inline}
		input.Order(&current, input.Parts(input.Text))
		request.Messages = append(request.Messages, current)
		r.historyInputs = append(r.historyInputs, input)
		r.PendingImages = r.PendingImages || len(input.Images) > 0
	}
	if r.round != nil {
		r.historyStart = len(r.round.History)
	}
	return len(inputs) > 0, nil
}

// Output 让插件草稿在投递前保持可中断，普通对话从首个正文增量开始流式投递。
func (r *State) Output(event provider.Event) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if err := r.generation.Err(); err != nil {
		return err
	}
	if event.ToolCall != nil {
		r.transition(planningTools)
	} else if (event.Text != "" || event.Buffered || event.Media != nil) && !r.plugin && r.phase != Planning {
		r.transition(streamOutput)
	}
	if len(r.steers) > 0 && r.phase == Streaming {
		r.cancelGeneration()
	}
	return r.generation.Err()
}

// BeginDelivery 在同一临界区检查追补并认领插件正文的下一段投递。
func (r *State) BeginDelivery() bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.steers) > 0 || !r.Active() {
		return false
	}
	r.transition(streamOutput)
	return true
}

// Pending 在投递边界检查是否已有新的用户要求。
func (r *State) Pending() bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return len(r.steers) > 0
}

// BeginTool 将检查追补和认领工具合为一个临界区。
func (r *State) BeginTool(ctx context.Context, confirm bool) bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if !r.Active() || len(r.steers) > 0 || ctx.Err() != nil {
		return false
	}
	r.transition(executingTool)
	if confirm {
		r.transition(confirmingTool)
	}
	r.toolContext = ctx
	return true
}

// confirmation 记录本地发送工具强制确认的起止，作废范围贯穿整次工具调用。
func (r *State) confirmation(wait bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.transition(executingTool)
	if wait {
		r.transition(confirmingTool)
	}
}

// SetVision 按本次请求实际选择的模型判断后续图片能否进入本轮。
func (r *State) SetVision(vision bool) {
	r.mutex.Lock()
	r.vision = vision
	r.mutex.Unlock()
}

// EndTool 等待撤销确认的调用退出，避免影响同一父调用中的下一项授权。
func (r *State) EndTool() (bool, error) {
	r.mutex.Lock()
	cancel, done := r.cancelVoid, r.voidDone
	r.cancelVoid, r.voidDone, r.toolContext = nil, nil, nil
	r.transition(planningTools)
	r.mutex.Unlock()
	if cancel == nil {
		return false, nil
	}
	cancel()
	if err := <-done; err != nil {
		return false, fmt.Errorf("void pending confirmations: %w", err)
	}
	return true, nil
}

// BindRound 将附件、回执和确认通知关联到本轮执行。
func (r *State) BindRound(round *messaging.Round) {
	r.round = round
	round.OnConfirmation = r.confirmation
}

// Generation 返回当前模型尝试使用的可中断上下文，仅执行协程读取。
func (r *State) Generation() context.Context { return r.generation }

// EndModel 在正文回执收齐后释放本次生成的上下文。
func (r *State) EndModel() { r.cancelGeneration() }

// ConfirmedText 在本段投递完成后按顺序重建本次生成可重放的正文，保留部分投递标记。
func (r *State) ConfirmedText() string {
	var text strings.Builder
	for _, entry := range r.round.History[r.historyStart:] {
		text.WriteString(entry.ModelText())
	}
	return text.String()
}

// MarkUnknown 标记取消时工具结果尚未确认，供停止命令在本轮退出后提示。
func (r *State) MarkUnknown() { r.Unknown = true }
