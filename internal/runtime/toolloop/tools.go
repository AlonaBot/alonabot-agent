package toolloop

import (
	"context"
	"encoding/json"
	"errors"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// executeTools 逐个执行调用副本。无转向控制时，每次调用前由投递方清空正文缓冲。
func (l *Loop) executeTools(ctx context.Context, calls []provider.ToolCall) ([]provider.ToolResult, error) {
	results := make([]provider.ToolResult, 0, len(calls))
	for _, call := range calls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if l.Turn == nil {
			if err := l.Emit(agentmessaging.Delta{Flush: true}); err != nil {
				return nil, err
			}
		}
		content, err := l.invoke(ctx, call)
		if err != nil {
			return nil, err
		}
		results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: content})
	}
	return results, nil
}

// invoke 处理一次调用的准入、执行与完成通知。认领前因追补跳过的调用不计数。
// 已认领的工具即使在等待确认时被追补作废，仍占用次数。
func (l *Loop) invoke(ctx context.Context, call provider.ToolCall) (string, error) {
	// 1. 检查执行上限，让待处理的追补仍能跳过本次操作。
	tool, exists := l.Catalog.ToolForCall(&call, l.Hooks.RequestTools)
	if l.steps == StepLimit && (l.Turn == nil || !l.Turn.Pending()) {
		return "", ErrToolLimit
	}
	if l.Turn != nil && !l.Turn.BeginTool(ctx, l.Catalog.Policy(tool.FullName()) == toolapi.PolicyConfirm) {
		return skippedOperation, nil
	}
	if exists {
		l.steps++
	}

	// 2. 发布开始事件后才执行工具，发布失败也要退出确认阶段。
	var outcome *agentapi.ToolResult
	if l.Publish != nil || l.Turn != nil {
		outcome = &agentapi.ToolResult{Call: agentapi.ToolCall{Name: tool.FullName(), CallID: call.ID, Arguments: call.Arguments}}
	}
	if l.Publish != nil {
		if err := l.Publish(agentapi.RunEvent{Kind: agentapi.ToolStarted, Call: &outcome.Call}); err != nil {
			if l.Turn != nil {
				_, cleanup := l.Turn.EndTool()
				return "", errors.Join(err, cleanup)
			}
			return "", err
		}
	}
	content, record, deliveries := tool.Invoke(l.Hooks.Records.Context(ctx), call.Arguments, outcome)
	l.Hooks.ToolDeliveries = append(l.Hooks.ToolDeliveries, deliveries...)
	var err error
	if l.Turn != nil {
		content, err = l.endTool(ctx, content, &record, outcome)
	}
	*l.Records = append(*l.Records, record)
	if err != nil {
		return "", err
	}
	if exists && record.Status == "ok" {
		l.Catalog.RecordUse(record.OriginalName)
	}

	// 3. 先写入 AfterRun 可见的步骤并发布完成事件，再检查父调用取消。
	if outcome == nil {
		outcome = runToolResult(call, content)
	} else {
		outcome.Text = content
	}
	l.Hooks.Result.Steps = append(l.Hooks.Result.Steps, agentapi.RunStep{Kind: agentapi.ToolStep, RequestID: l.Hooks.Meta.RequestID, Tool: outcome})
	if l.Publish != nil {
		if err := l.Publish(agentapi.RunEvent{Kind: agentapi.ToolFinished, Result: outcome}); err != nil {
			return "", err
		}
	}
	return content, ctx.Err()
}

// endTool 等待确认撤销结束，区分追补跳过、明确取消和执行结果未知。
func (l *Loop) endTool(ctx context.Context, content string, record *agentmemory.ToolCallRecord, outcome *agentapi.ToolResult) (string, error) {
	voided, voidError := l.Turn.EndTool()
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
			l.Turn.MarkUnknown()
		}
	}
	return content, voidError
}

// runToolResult 将完整参数与工具结果交给轮次钩子观察，保留当前调用关联。
func runToolResult(call provider.ToolCall, content string) *agentapi.ToolResult {
	raw, _ := json.Marshal(content) // 字符串编码不会失败。
	return &agentapi.ToolResult{Call: agentapi.ToolCall{Name: call.Name, CallID: call.ID, Arguments: call.Arguments}, Raw: raw, Text: content}
}
