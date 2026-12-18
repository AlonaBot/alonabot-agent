package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
	"gorm.io/gorm"
)

const toolStepLimit = 20

// ErrToolLimit 标识本轮实际执行工具次数已经达到上限。
var (
	ErrToolLimit = errors.New("tool call limit reached")
)

// runToolLoop 按实际顺序推进模型和工具，每次工具调用前完成当前正文投递并记录安全调用结果。
func runToolLoop(ctx context.Context, db *gorm.DB, request provider.Request, catalog *agenttools.Catalog, searchTools bool, stream agentconfig.ConversationStream, emit func(agentmessaging.Delta) error, h *agenthooks.Run, records *[]agentmemory.ToolCallRecord, publish func(agentapi.RunEvent) error, steer func(bool) []string) error {
	if searchTools {
		catalog.EnableSearch()
	}
	steps := 0
	closing := false

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 1. 转向、模型输出和工具结果共用同一序列，压缩只读取上次请求之后的新增消息。
		if steer != nil {
			inputs := steer(closing)
			if closing && len(inputs) == 0 {
				return nil
			}
			for _, input := range inputs {
				request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, Content: input})
			}
		}

		// 2. 收集模型响应并记录用量，正文增量先交给外层投递。
		request.Tools = catalog.Definitions
		var text strings.Builder
		var calls []provider.ToolCall
		model, result, err := stream(request, func(event provider.Event) error {
			if event.Text != "" {
				text.WriteString(event.Text)
				if err := emit(agentmessaging.Delta{Text: event.Text}); err != nil {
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
		if err := agentconfig.RecordUsage(ctx, db, model, time.Now(), result.Usage); err != nil {
			return fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		// 3. 插件轮次投递后再决定是否收尾；迟到的输入沿用本轮工具额度和已加载目录。
		closing = len(calls) == 0
		if closing && steer == nil {
			return nil
		}
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleAssistant, Content: text.String(), ToolCalls: calls})
		if closing {
			if err := emit(agentmessaging.Delta{Flush: true}); err != nil {
				return err
			}
			continue
		}

		// 4. 按调用顺序执行工具，完整 ToolCall 由目标协议决定是否回传私有 Replay。
		results := make([]provider.ToolResult, 0, len(calls))
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			if steps == toolStepLimit {
				return ErrToolLimit
			}
			if err := emit(agentmessaging.Delta{Flush: true}); err != nil {
				return err
			}
			tool, exists := catalog.ToolForCall(call.Name)
			if h.RequestTools != nil {
				exists = exists && slices.Contains(*h.RequestTools, call.Name)
			}
			if !exists {
				tool = catalog.Unknown(call.Name)
			} else {
				steps++
			}
			var outcome *agentapi.ToolResult
			if publish != nil {
				outcome = &agentapi.ToolResult{Call: agentapi.ToolCall{Name: tool.FullName(), CallID: call.ID, Arguments: call.Arguments}}
				if err := publish(agentapi.RunEvent{Kind: agentapi.ToolStarted, Call: &outcome.Call}); err != nil {
					return err
				}
			}
			content, record := tool.Invoke(ctx, call.Arguments, outcome)
			*records = append(*records, record)
			if exists && record.Status == "ok" {
				catalog.RecordUse(record.OriginalName)
			}

			// 无论工具是否执行（未知工具记为 NotFound 结果），都先记录步骤再检查取消，使 AfterRun 看到完整步骤。
			if outcome == nil {
				outcome = runToolResult(call, content)
			} else {
				outcome.Text = content
			}
			h.Result.Steps = append(h.Result.Steps, agentapi.RunStep{Kind: agentapi.ToolStep, RequestID: h.Meta.RequestID, Tool: outcome})
			if publish != nil {
				if err := publish(agentapi.RunEvent{Kind: agentapi.ToolFinished, Result: outcome}); err != nil {
					return err
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: content})
		}

		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, ToolResults: results, Images: catalog.ResultImages})
		catalog.ResultImages = nil
	}
}

// runToolResult 将完整参数与工具结果交给轮次钩子观察，保留当前调用关联。
func runToolResult(call provider.ToolCall, content string) *agentapi.ToolResult {
	raw, _ := json.Marshal(content) // 字符串编码不会失败。
	return &agentapi.ToolResult{Call: agentapi.ToolCall{Name: call.Name, CallID: call.ID, Arguments: call.Arguments}, Raw: raw, Text: content}
}
