package messaging

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/contracts/markdown"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

type bodyStream struct {
	generation context.Context
	chunks     chan string
	done       chan struct{}
	results    []message.StreamMessage
	err        error
}

// StreamConversation 按工具边界结束当前 Stream，等待投递回执后继续执行工具。
func (r *Round) StreamConversation(run func(func(Delta) error) error, delivery func(agentapi.TurnDelivery)) error {
	var current *bodyStream
	finish := func() error {
		if current == nil {
			return nil
		}
		body := current
		current = nil
		close(body.chunks)
		<-body.done
		r.recordBody(body.results, body.err, delivery)
		if body.err == nil && r.canEditMarkdown() {
			r.renderBody(body)
		}
		return body.err
	}
	emit := func(delta Delta) error {
		if delta.Flush {
			return finish()
		}
		if delta.Text == "" {
			return nil
		}
		if current == nil {
			body := &bodyStream{generation: delta.Generation, chunks: make(chan string, 1), done: make(chan struct{})}
			current = body
			// 每段只有 Stream 读取协程；关闭 chunks 结束正文，done 发布完整回执。
			go func() {
				body.results, body.err = r.conversation.Stream(func(ctx context.Context) (string, error) {
					if err := body.generation.Err(); err != nil {
						return "", err
					}
					select {
					case <-body.generation.Done():
						return "", body.generation.Err()
					case text, ok := <-body.chunks:
						if err := body.generation.Err(); err != nil {
							return "", err
						}
						if !ok {
							return "", io.EOF
						}
						return text, nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				})
				close(body.done)
			}()
		}
		select {
		case current.chunks <- delta.Text:
			return nil
		case <-current.done:
			return finish()
		case <-delta.Generation.Done():
			return delta.Generation.Err()
		case <-r.context.Done():
			return r.context.Err()
		}
	}
	err := run(emit)
	return errors.Join(err, finish())
}

func (r *Round) canEditMarkdown() bool {
	return !r.scheduled && slices.ContainsFunc(r.conversation.Event().Capabilities, func(c message.Capability) bool {
		return c.Name == adapterops.EditCapability && c.Supported
	}) && slices.ContainsFunc(r.description.Formats, func(f message.MessageFormat) bool {
		return f.Name == string(message.StandardMarkdown) && f.Status == message.SupportSupported
	})
}

// renderBody 只更新已确认消息的显示，编辑回执不参与正文历史和投递判定。
func (r *Round) renderBody(body *bodyStream) {
	inCode := false
	for _, part := range body.results {
		// 从代码块中间开始的消息缺少开围栏，单独解析会误删代码里的格式符，保留原文。
		continued := inCode
		if strings.Count(part.Text, "```")%2 == 1 {
			inCode = !inCode
		}
		if part.Ref == "" || part.Unknown || part.Accepted != part.Text || continued {
			continue
		}
		// 与 Core 使用同一解析器，只为实际生成的格式实体发起编辑。
		rich, err := markdown.RichText(part.Text)
		if err != nil {
			slog.Warn("Agent could not render streamed Markdown", "ref", part.Ref, "error", err)
			continue
		}
		if len(rich.Entities) == 0 {
			continue
		}
		if body.generation.Err() != nil || r.context.Err() != nil {
			return
		}
		result, err := r.conversation.Edit(part.Ref, message.Markdown(part.Text))
		if err != nil || result.Status != message.SendAccepted {
			slog.Warn("Agent could not confirm the streamed Markdown edit", "ref", part.Ref, "receipt", SendReceipt(result, err))
		}
	}
}

// recordBody 逐条报告平台消息的投递记录，并合并为一条历史。
func (r *Round) recordBody(results []message.StreamMessage, err error, report func(agentapi.TurnDelivery)) {
	deliveries := make([]agentapi.TurnDelivery, 0, len(results))
	for i, stream := range results {
		receipts := make([]Receipt, 0, len(stream.Results))
		for _, result := range stream.Results {
			receipts = append(receipts, SendReceipt(result, nil))
		}

		// Stream 遇错即停，错误只属于最后一条消息。
		var failure error
		if i == len(results)-1 {
			failure = err
		}
		deliveries = append(deliveries, newDelivery(stream.Text, stream.Accepted, stream.Unknown, receipts, failure))
	}
	if len(results) == 0 && err != nil {
		deliveries = append(deliveries, newDelivery("", "", false, nil, err))
	}
	for _, delivery := range deliveries {
		report(delivery)
	}
	r.RecordBody(deliveries...)
}

// TextLimit 返回目标会话声明的文本限额。
func (r *Round) TextLimit() *message.TextLimit {
	for _, format := range r.description.Formats {
		if format.Name == string(message.StandardText) {
			return format.TextLimit
		}
	}
	return nil
}

// Delta 把正文增量或工具前的投递边界交给发送器，Flush 完成后才继续执行工具。
type Delta struct {
	Generation context.Context
	Text       string
	Flush      bool // 为 true 时 text 为空；emit 须完成当前正文投递后返回，才可执行发送工具。
}
