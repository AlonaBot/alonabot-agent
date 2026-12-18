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
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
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
func runToolLoop(ctx context.Context, db *gorm.DB, request provider.Request, catalog *agenttools.Catalog, searchTools bool, stream agentconfig.ConversationStream, emit func(agentmessaging.Delta) error, h *agenthooks.Run, records *[]agentmemory.ToolCallRecord, publish func(agentapi.RunEvent) error, run *turnRun) error {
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
		generation := ctx
		historyStart := 0
		if run != nil {
			if !run.beginModel(ctx, closing, &request, catalog) {
				return nil
			}
			generation = run.generation
			historyStart = len(run.round.History)
		}

		// 2. 收集模型响应并记录用量，正文增量先交给外层投递。
		request.Tools = catalog.Definitions
		var text strings.Builder
		var calls []provider.ToolCall
		model, result, err := stream(request, func(event provider.Event) error {
			if run != nil {
				if err := run.output(event); err != nil {
					return err
				}
			}
			if event.Text != "" {
				text.WriteString(event.Text)
				if err := emit(agentmessaging.Delta{Text: event.Text, Generation: generation}); err != nil {
					return err
				}
			}
			if event.ToolCall != nil {
				calls = append(calls, *event.ToolCall)
			}
			return nil
		})
		if err == nil {
			if usageError := agentconfig.RecordUsage(ctx, db, model, time.Now(), result.Usage); usageError != nil {
				return fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, usageError)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// 3. 收齐平台回执后再决定重发或收尾；转向时只重放平台确认的正文。
		closing = len(calls) == 0
		if run != nil {
			flushError := emit(agentmessaging.Delta{Flush: true})
			replaced := run.pending()
			interrupted := generation.Err() != nil
			run.cancelGeneration()
			if replaced && interrupted {
				if errors.Is(err, context.Canceled) || errcode.Of(err) == errcode.Cancelled {
					err = nil
				}
				if errors.Is(flushError, context.Canceled) || errcode.Of(flushError) == errcode.Cancelled {
					flushError = nil
				}
			}
			if err != nil || flushError != nil {
				return errors.Join(err, flushError)
			}
			if replaced || closing {
				text.Reset()
				for _, entry := range run.round.History[historyStart:] {
					text.WriteString(entry.ModelText())
				}
				if closing && text.Len() == 0 {
					continue
				}
			}
		} else if err != nil || closing {
			return err
		}
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleAssistant, Content: text.String(), ToolCalls: calls})
		if closing {
			continue
		}

		// 4. 按调用顺序执行工具，完整 ToolCall 由目标协议决定是否回传私有 Replay。
		results := make([]provider.ToolResult, 0, len(calls))
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			if run == nil {
				if err := emit(agentmessaging.Delta{Flush: true}); err != nil {
					return err
				}
			}
			tool, exists := catalog.ToolForCall(call.Name)
			if h.RequestTools != nil {
				exists = exists && slices.Contains(*h.RequestTools, call.Name)
			}
			if !exists {
				tool = catalog.Unknown(call.Name)
			}
			if steps == toolStepLimit && (run == nil || !run.pending()) {
				return ErrToolLimit
			}
			if run != nil && !run.beginTool(ctx, catalog.Policy(tool.FullName()) == toolapi.PolicyConfirm) {
				results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: skippedOperation})
				continue
			}
			if exists {
				steps++
			}
			var outcome *agentapi.ToolResult
			if publish != nil || run != nil {
				outcome = &agentapi.ToolResult{Call: agentapi.ToolCall{Name: tool.FullName(), CallID: call.ID, Arguments: call.Arguments}}
			}
			if publish != nil {
				if err := publish(agentapi.RunEvent{Kind: agentapi.ToolStarted, Call: &outcome.Call}); err != nil {
					if run != nil {
						_, cleanup := run.endTool()
						return errors.Join(err, cleanup)
					}
					return err
				}
			}
			content, record := tool.Invoke(ctx, call.Arguments, outcome)
			if run != nil {
				voided, voidError := run.endTool()
				if voided && ctx.Err() == nil && outcome.Failure != nil && outcome.Failure.Code == errcode.Cancelled.String() {
					content = skippedOperation
					record.Status = "skipped"
					record.ResultSummary = content
				}
				if ctx.Err() != nil && outcome.Failure != nil && len(outcome.Raw) == 0 && record.Status != "denied" {
					if outcome.Failure.Code == errcode.Cancelled.String() {
						record.Status = "cancelled"
					} else {
						record.Status = "unknown"
						run.unknown = true
					}
				}
				if voidError != nil {
					*records = append(*records, record)
					return voidError
				}
			}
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

		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, ToolResults: results})
	}
}

// runToolResult 将完整参数与工具结果交给轮次钩子观察，保留当前调用关联。
func runToolResult(call provider.ToolCall, content string) *agentapi.ToolResult {
	raw, _ := json.Marshal(content) // 字符串编码不会失败。
	return &agentapi.ToolResult{Call: agentapi.ToolCall{Name: call.Name, CallID: call.ID, Arguments: call.Arguments}, Raw: raw, Text: content}
}
