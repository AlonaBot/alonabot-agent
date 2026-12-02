package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/provider"
	"gorm.io/gorm"
)

const toolStepLimit = 20 // 按单轮实际提交执行的 ToolCall 计数，同一响应的每次调用各占一步。

var (
	errToolLimit  = errors.New("tool call limit reached")
	errModelUsage = errcode.Internal.New("could not record model usage")
)

// conversationDelta 将正文增量或富消息发送边界交给外层。
type conversationDelta struct {
	text  string
	flush bool // 为 true 时 text 为空；emit 须完成当前正文投递后返回，才可执行发送工具。
}

// runToolLoop 按模型与工具的实际顺序推进一轮，并保留取消前已执行的步骤。
func runToolLoop(ctx context.Context, logger *slog.Logger, db *gorm.DB, request provider.Request, catalog toolCatalog, searchTools bool, stream conversationStream, emit func(conversationDelta) error, h *hookRun) error {
	if searchTools {
		catalog.enableSearch()
	}
	steps := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 1. 收集模型响应并记录用量，正文增量先交给外层投递。
		request.Tools = catalog.definitions
		var text strings.Builder
		var calls []provider.ToolCall
		model, result, err := stream(request, func(event provider.Event) error {
			if event.Text != "" {
				text.WriteString(event.Text)
				if err := emit(conversationDelta{text: event.Text}); err != nil {
					return err
				}
			}
			if event.ToolCall != nil {
				calls = append(calls, *event.ToolCall)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := recordUsage(ctx, db, model, time.Now(), result.Usage); err != nil {
			return fmt.Errorf("%w: %w", errModelUsage, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(calls) == 0 {
			return nil
		}
		// 2. 按调用顺序执行工具，将完整调用与结果交给模型继续生成。
		// 保留完整 ToolCall，由目标协议决定是否回传私有 Replay。
		request.Messages = append(request.Messages, provider.Message{Role: roleAssistant, Content: text.String(), ToolCalls: calls})
		results := make([]provider.ToolResult, 0, len(calls))
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			if steps == toolStepLimit {
				return errToolLimit
			}
			var content string
			tool, exists := catalog.byName[call.Name]
			// 当前目录仍供工具搜索使用，执行时同时遵守本次请求的 Patch 子集。
			if h.requestTools != nil {
				exists = exists && slices.Contains(*h.requestTools, call.Name)
			}
			if !exists {
				content = toolResult("", errcode.NotFound.New("unknown tool"))
			} else {
				steps++
				if err := emit(conversationDelta{flush: call.Name == sendMessageToolName}); err != nil {
					return err
				}
				content = tool.invoke(ctx, logger, call.Arguments)
			}
			// 先确认已执行步骤，再响应取消，避免 AfterRun 丢失执行事实。
			h.result.Steps = append(h.result.Steps, agentapi.RunStep{Kind: agentapi.ToolStep, RequestID: h.meta.RequestID, Tool: runToolResult(call, content)})
			if err := ctx.Err(); err != nil {
				return err
			}
			results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: content})
		}
		request.Messages = append(request.Messages, provider.Message{Role: roleUser, ToolResults: results})
	}
}

// runToolResult 将工具返回的完整文本编码为观察步骤，保留调用参数和原始文本。
func runToolResult(call provider.ToolCall, content string) *agentapi.ToolResult {
	raw, _ := json.Marshal(content)
	result := &agentapi.ToolResult{Call: agentapi.ToolCall{Name: call.Name, CallID: call.ID, Arguments: call.Arguments}, Raw: raw, Text: content}
	return result
}
