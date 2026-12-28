package messaging

import (
	"context"
	"errors"
	"fmt"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"io"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/contracts/markdown"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
)

type bodyStream struct {
	generation context.Context
	chunks     chan string
	done       chan struct{}
	results    []message.StreamMessage
	err        error
}

// StreamConversation 在工具执行前等待当前正文的投递回执。
func (r *Round) StreamConversation(run func(func(Delta) error) error, delivery func(turnapi.Delivery)) error {
	markdownSupported := !r.scheduled && slices.ContainsFunc(r.description.Formats, func(f message.Format) bool {
		return f.Name == string(message.StandardMarkdown) && f.Status == message.SupportSupported
	})
	editable := markdownSupported && slices.ContainsFunc(r.conversation.Event().Capabilities, func(c message.Capability) bool {
		return c.Name == adapterops.EditCapability && c.Supported
	})
	var buffered strings.Builder
	var generation context.Context
	var current *bodyStream

	finish := func() error {
		if buffered.Len() > 0 {
			text := buffered.String()
			buffered.Reset()
			return r.sendBufferedBody(generation, text, delivery)
		}
		if current == nil {
			return nil
		}
		body := current
		current = nil
		close(body.chunks)
		<-body.done
		r.recordBody(body.results, body.err, delivery)
		if body.err == nil && editable {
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
		// 无法编辑时 SDK 也要等到 EOF 才发送，此处保留整段以决定首发格式。
		if markdownSupported && !editable {
			if err := delta.Generation.Err(); err != nil {
				return err
			}
			generation = delta.Generation
			buffered.WriteString(delta.Text)
			return r.context.Err()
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

// sendBufferedBody 在工具执行前同步投递整段正文，历史保留模型原文。
func (r *Round) sendBufferedBody(generation context.Context, text string, report func(turnapi.Delivery)) error {
	// 1. 只有明确拒绝才可重发，其他结果即使伴随错误也按原回执上报。
	if r.fitsMarkdown(text) && hasMarkdownEntities(text, "") && generation.Err() == nil && r.context.Err() == nil {
		result, err := r.conversation.Send(message.Markdown(text), sendapi.Options{ForwardConfig: true})
		if result == nil || result.Status != message.SendRejected {
			delivery := SentDelivery(text, result, err)
			report(delivery)
			r.RecordBody(delivery)
			return errors.Join(err, r.context.Err())
		}
		receipt := SendReceipt(result, err)
		slog.Info(fmt.Sprintf("Agent Markdown reply to %q was rejected (%s). Retrying as streamed text", r.conversation.Session(), provider.SanitizeErrorSummary(receipt.Error)), "receipt", receipt)
	}

	// 2. 由 SDK 按平台限额分段。中断时一并交回未发正文，供 Stream 记录投递状态。
	results, err := r.conversation.Stream(func(context.Context) (string, error) {
		if err := generation.Err(); err != nil {
			return text, err
		}
		if err := r.context.Err(); err != nil {
			return text, err
		}
		return text, io.EOF
	})
	// 父调用已取消时 SDK 会跳过读取回调，仍需上报已生成的正文。
	if len(results) == 0 && r.conversation.Err() != nil {
		results = []message.StreamMessage{{Text: text}}
	}
	r.recordBody(results, err, report)
	return err
}

// fitsMarkdown 同时遵守 Stream 的发送限额和目标格式对原文的限额。
func (r *Round) fitsMarkdown(text string) bool {
	for _, c := range r.conversation.Event().Capabilities {
		if c.Name == adapterops.SendCapability && c.Supported && exceedsTextLimit(text, c.TextLimit) {
			return false
		}
	}
	for _, f := range r.description.Formats {
		if (f.Name == string(message.StandardText) || f.Name == string(message.StandardMarkdown)) && exceedsTextLimit(text, f.TextLimit) {
			return false
		}
	}
	return true
}

func exceedsTextLimit(text string, limit *message.TextLimit) bool {
	if limit == nil {
		return false
	}
	length := len(text)
	switch limit.Unit {
	case message.TextUnicodeCodePoints:
		length = utf8.RuneCountInString(text)
	case message.TextUTF16CodeUnits:
		length = 0
		for _, r := range text {
			length += utf16.RuneLen(r)
		}
	}
	return uint64(length) > limit.Max
}

func hasMarkdownEntities(text, ref string) bool {
	rich, err := markdown.RichText(text)
	if err != nil {
		slog.Warn("Agent could not render streamed Markdown", "ref", ref, "error", err)
		return false
	}
	return len(rich.Entities) > 0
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
		if !hasMarkdownEntities(part.Text, part.Ref) {
			continue
		}
		if body.generation.Err() != nil || r.context.Err() != nil {
			return
		}
		result, err := r.conversation.Edit(part.Ref, message.Markdown(part.Text))
		if err != nil || result.Status != message.SendAccepted {
			receipt := SendReceipt(result, err)
			slog.Warn(fmt.Sprintf("Agent Markdown edit of %q returned %s: %s", part.Ref, receipt.Status, provider.SanitizeErrorSummary(receipt.Error)), "ref", part.Ref, "receipt", receipt)
		}
	}
}

// recordBody 逐条报告平台消息的投递记录，并合并为一条历史。
func (r *Round) recordBody(results []message.StreamMessage, err error, report func(turnapi.Delivery)) {
	deliveries := make([]turnapi.Delivery, 0, len(results))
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
