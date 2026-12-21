package toolloop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// generate 先登记模型事件再投递正文。生成中断时仍需确认已发出的片段。
func (l *Loop) generate(ctx context.Context, request provider.Request) (provider.Message, error) {
	// 1. 按本次请求可见的工具生成回复，同步转发正文增量。
	generation := ctx
	if l.Turn != nil {
		generation = l.Turn.Generation()
	}
	reply := provider.Message{Role: provider.RoleAssistant}
	request.Tools = l.Catalog.HookDefinitions()
	var text strings.Builder
	model, result, err := l.Stream(request, func(event provider.Event) error {
		if l.Turn != nil {
			if err := l.Turn.Output(event); err != nil {
				return err
			}
		}
		if event.Text != "" {
			text.WriteString(event.Text)
			if err := l.Emit(agentmessaging.Delta{Text: event.Text, Generation: generation}); err != nil {
				return err
			}
		}
		if event.ToolCall != nil {
			reply.ToolCalls = append(reply.ToolCalls, *event.ToolCall)
		}
		return nil
	})

	// 2. 只记录成功请求的用量，父调用取消时停止投递。
	if err == nil {
		if usageError := models.RecordUsage(ctx, l.DB, model, time.Now(), result.Usage); usageError != nil {
			return reply, fmt.Errorf("%w: %w", models.ErrModelUsage, usageError)
		}
	}
	if ctx.Err() != nil {
		return reply, ctx.Err()
	}

	// 3. 可转向的轮次即使生成失败也要等待平台回执。
	reply.Content = text.String()
	if l.Turn != nil {
		err = l.confirm(&reply, err)
	}
	return reply, err
}

// confirm 等待本次投递结束。转向或收尾时只重放本次生成以来平台已确认的正文。
func (l *Loop) confirm(reply *provider.Message, streamError error) error {
	flushError := l.Emit(agentmessaging.Delta{Flush: true})
	replaced := l.Turn.Pending()
	interrupted := l.Turn.Generation().Err() != nil
	l.Turn.EndModel()
	if replaced && interrupted {
		streamError = ignoreCancellation(streamError)
		flushError = ignoreCancellation(flushError)
	}
	if streamError != nil || flushError != nil {
		return errors.Join(streamError, flushError)
	}
	if replaced || len(reply.ToolCalls) == 0 {
		reply.Content = l.Turn.ConfirmedText()
	}
	return nil
}

// ignoreCancellation 仅在追补打断生成时消除本地或远端的取消错误。
func ignoreCancellation(err error) error {
	if errors.Is(err, context.Canceled) || errcode.Of(err) == errcode.Cancelled {
		return nil
	}
	return err
}
