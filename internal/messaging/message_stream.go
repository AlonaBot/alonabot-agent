package messaging

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

type bodyStream struct {
	chunks  chan string
	done    chan struct{}
	text    strings.Builder
	results []*message.SendResult
	err     error
}

// StreamConversation 按工具边界结束当前 Stream，等待投递回执后继续执行工具。
func (r *Round) StreamConversation(run func(func(Delta) error) error, delivery func(string, []Receipt)) error {
	var current *bodyStream
	finish := func() error {
		if current == nil {
			return nil
		}
		body := current
		current = nil
		close(body.chunks)
		<-body.done
		r.recordBody(body.text.String(), body.results, body.err, delivery)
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
			body := &bodyStream{chunks: make(chan string, 1), done: make(chan struct{})}
			current = body
			// 每段只有 Stream 读取协程；关闭 chunks 结束正文，done 发布完整回执。
			go func() {
				body.results, body.err = r.conversation.Stream(func(ctx context.Context) (string, error) {
					select {
					case text, ok := <-body.chunks:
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
			current.text.WriteString(delta.Text)
			return nil
		case <-current.done:
			return finish()
		case <-r.context.Done():
			return r.context.Err()
		}
	}
	err := run(emit)
	return errors.Join(err, finish())
}

// recordBody 保存已发正文与完整回执，未确认的分块保留失败说明。
func (r *Round) recordBody(text string, results []*message.SendResult, err error, delivery func(string, []Receipt)) {
	receipts := make([]Receipt, 0, len(results))
	complete := err == nil
	var refs []string
	for _, result := range results {
		refs = append(refs, result.Refs()...)
		receipts = append(receipts, SendReceipt(result, err))
		complete = complete && result.Status == message.SendAccepted
	}
	if len(results) == 0 && err != nil {
		receipts = append(receipts, SendReceipt(nil, err))
	}
	delivery(text, receipts)
	if complete {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Content: text, References: refs})
	} else if len(results) > 0 {
		content := "[body delivery incomplete]\n" + text + "\n" + MessageJSON(receipts)
		if err != nil {
			content += "\n" + err.Error()
		}
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Content: content, References: refs})
	}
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
	Text  string
	Flush bool // 为 true 时 text 为空；emit 须完成当前正文投递后返回，才可执行发送工具。
}
