package agent

import (
	"context"
	"errors"
	"io"
	"iter"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// streamConversation 运行工具循环并按段投递正文，每段投递结果（含失败）都记入 h 供 AfterRun 读取。
func (r *messageRound) streamConversation(run func(func(conversationDelta) error) error, h *hookRun) error {
	// 1. 用 Pull 暂停 Provider 工具循环；flush 后先完成当前正文投递，再拉取并执行发送工具。
	var providerError error
	next, stop := iter.Pull(func(yield func(conversationDelta) bool) {
		providerError = run(func(delta conversationDelta) error {
			if !yield(delta) {
				return context.Canceled
			}
			return nil
		})
	})
	defer stop() // 提前返回时让暂停的 yield 返回 false，结束迭代。

	// 2. 每段非空正文独占一次 Stream，富消息后的正文另起消息。
	for {
		first, ok := next()
		if !ok {
			return providerError
		}
		if first.text == "" {
			continue
		}

		var text strings.Builder
		pending := first.text
		results, err := r.conversation.Stream(func(context.Context) (string, error) {
			if pending != "" {
				delta := pending
				pending = ""
				text.WriteString(delta)
				return delta, nil
			}
			for {
				delta, ok := next()
				if !ok {
					if providerError != nil && !errors.Is(providerError, errToolLimit) {
						// Provider 错误链可能含 io.EOF；用独立错误避免 Stream 把失败当作正常结束。
						return "", errcode.Unavailable.New("provider conversation failed")
					}
					return "", io.EOF
				}
				if delta.flush {
					return "", io.EOF
				}
				if delta.text != "" {
					text.WriteString(delta.text)
					return delta.text, nil
				}
			}
		})

		// 3. 无论投递是否完整，都先将本段回执交给 AfterRun；没有结果的失败也记录一条回执。
		var receipts []messageReceipt
		for _, result := range results {
			receipts = append(receipts, sendReceipt(result, err))
		}
		if len(results) == 0 && err != nil {
			receipts = append(receipts, sendReceipt(nil, err))
		}
		h.delivery(text.String(), receipts)

		// 4. 追加正文历史；投递不完整时附上回执和错误。
		complete := err == nil
		for _, result := range results {
			complete = complete && result.Status == message.SendAccepted
		}
		if complete {
			r.history = append(r.history, conversationEntry{Role: roleAssistant, Content: text.String()})
		} else if len(results) > 0 {
			// 编辑或分块失败时保留已发事实，并明确生成文本的投递未全部确认。
			var receipts []messageReceipt
			for _, result := range results {
				receipts = append(receipts, sendReceipt(result, nil))
			}
			content := "[body delivery incomplete]\n" + text.String() + "\n" + messageJSON(receipts)
			if err != nil {
				content += "\n" + err.Error()
			}
			r.history = append(r.history, conversationEntry{Role: roleAssistant, Content: content})
		}
		if err != nil {
			return errors.Join(providerError, err)
		}
	}
}

// textLimit 返回目标会话 text 格式声明的文本限额；未声明时返回 nil。
func (r *messageRound) textLimit() *message.TextLimit {
	for _, format := range r.description.Formats {
		if format.Name == "text" {
			return format.TextLimit
		}
	}
	return nil
}
