package messaging

import (
	"context"
	"errors"
	"io"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

type bodyStream struct {
	chunks  chan string
	done    chan struct{}
	results []message.StreamMessage
	err     error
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
			generation := delta.Generation
			body := &bodyStream{chunks: make(chan string, 1), done: make(chan struct{})}
			current = body
			// 每段只有 Stream 读取协程；关闭 chunks 结束正文，done 发布完整回执。
			go func() {
				body.results, body.err = r.conversation.Stream(func(ctx context.Context) (string, error) {
					if err := generation.Err(); err != nil {
						return "", err
					}
					select {
					case <-generation.Done():
						return "", generation.Err()
					case text, ok := <-body.chunks:
						if err := generation.Err(); err != nil {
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
