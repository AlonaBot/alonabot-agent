package toolloop

import (
	"context"
	"crypto/sha512"
	"encoding/json"
	"errors"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// executeTools 仅在整批成功且一致请求结束时收尾。强制拦截后补齐未执行的结果供追补重放。
func (l *Loop) executeTools(ctx context.Context, calls []provider.ToolCall) ([]provider.ToolResult, bool, error) {
	results := make([]provider.ToolResult, 0, len(calls))
	unanimous, stop := true, false
	for _, call := range calls {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if stop {
			results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: "Tool skipped because a hook stopped the batch"})
			continue
		}
		if l.Turn == nil {
			if err := l.Emit(agentmessaging.Delta{Flush: true}); err != nil {
				return nil, false, err
			}
		}
		content, terminate, blocked, err := l.invoke(ctx, call)
		if err != nil {
			return nil, false, err
		}
		stop = blocked && terminate
		unanimous = unanimous && terminate
		results = append(results, provider.ToolResult{ToolCallID: call.ID, Content: content})
	}
	return results, stop || unanimous, nil
}

// invoke 在认领前改写调用副本，认领后即使被拦截或确认作废也占用次数。
func (l *Loop) invoke(ctx context.Context, call provider.ToolCall) (string, bool, bool, error) {
	// 已有追补直接跳过，钩子期间到达的输入由 BeginTool 再检查。
	tool, exists := l.Catalog.ToolForCall(&call, l.Hooks.RequestTools)
	if l.Turn != nil && l.Turn.Pending() {
		return skippedOperation, false, false, nil
	}
	outcome := &agentapi.ToolResult{Call: agentapi.ToolCall{Name: tool.FullName(), CallID: call.ID, Arguments: call.Arguments}}
	skip := func(text string) (string, bool, bool, error) {
		*l.Records = append(*l.Records, tool.Skipped(l.Hooks.Records, outcome.Call.Arguments, text))
		return text, false, false, nil
	}
	if l.stopReason == ErrToolFailures {
		return skip(failuresReached)
	}
	if l.CallLimit > 0 && l.steps == l.CallLimit {
		l.stopReason = ErrToolLimit
		return skip(limitReached)
	}
	var denial, err error
	var stop bool
	if exists {
		denial, stop, err = l.Hooks.BeforeToolCall(ctx, &outcome.Call)
		if err != nil {
			return "", false, false, err
		}
	}
	if l.Turn != nil && !l.Turn.BeginTool(ctx, denial == nil && l.Catalog.Policy(tool.FullName()) == toolapi.PolicyConfirm) {
		return skippedOperation, false, false, nil
	}
	if exists {
		l.steps++
	}

	key := identify(outcome.Call.Name, outcome.Call.Arguments)
	key.unknown = !exists
	if denial == nil && l.repeats.block(key) {
		if l.Turn != nil {
			_, err = l.Turn.EndTool()
			if err != nil {
				return "", false, false, err
			}
		}
		return skip(l.observe(key, "repeated", repeatBlocked, nil))
	}
	return l.execute(ctx, tool, outcome, key, denial, stop)
}

// execute 保留钩子拦截和未知工具的调用事件、失败信息及步骤。
func (l *Loop) execute(ctx context.Context, tool agenttools.Tool, outcome *agentapi.ToolResult, key invocation, denial error, stop bool) (string, bool, bool, error) {
	var err error

	// 1. 开始事件和执行共用最终参数，发布失败也要退出确认阶段。
	if l.Publish != nil {
		if err := l.Publish(agentapi.RunEvent{Kind: agentapi.ToolStarted, Call: &outcome.Call}); err != nil {
			if l.Turn != nil {
				_, cleanup := l.Turn.EndTool()
				err = errors.Join(err, cleanup)
			}
			return "", false, false, err
		}
	}
	tool.Review = l.Review
	record, deliveries, terminate, images := tool.Invoke(l.Hooks.Records.Context(ctx), outcome, denial)
	l.Catalog.ResultImages = append(l.Catalog.ResultImages, images...)
	l.Hooks.ToolDeliveries = append(l.Hooks.ToolDeliveries, deliveries...)
	if l.Turn != nil {
		outcome.Text, err = l.endTool(ctx, outcome.Text, &record, outcome)
	}
	// 没有订阅方的入口沿用以文字填充的原始结果。
	if l.Turn == nil && l.Publish == nil && len(outcome.Raw) == 0 {
		outcome.Raw, _ = json.Marshal(outcome.Text) // 字符串编码不会失败。
	}
	if !key.unknown && record.Status == "ok" {
		l.Catalog.RecordUse(record.OriginalName)
	}

	// 2. 过滤完成后才保存摘要，过滤失败仍发布已执行的步骤和回执。
	if !key.unknown && denial == nil && record.Status != "skipped" {
		changed, hookErr := l.Hooks.AfterToolCall(ctx, outcome)
		// 搜索成功时历史只留固定摘要，不保存第三方工具定义。
		if changed && (record.OriginalName != agenttools.SearchToolsName || record.Status != "ok") {
			record.ResultSummary = tool.ResultSummary(outcome.Text)
		}
		err = errors.Join(err, hookErr)
		if hookErr != nil {
			record.ResultSummary = "Tool result withheld because AfterToolCall failed"
		}
	}
	*l.Records = append(*l.Records, record)
	l.Hooks.Result.Steps = append(l.Hooks.Result.Steps, agentapi.RunStep{Kind: agentapi.ToolStep, RequestID: l.Hooks.Meta.RequestID, Tool: outcome})
	if l.Publish != nil {
		err = errors.Join(err, l.Publish(agentapi.RunEvent{Kind: agentapi.ToolFinished, Result: outcome}))
	}
	text := l.observe(key, record.Status, outcome.Text, images)
	return text, stop || terminate && record.Status == "ok", denial != nil, errors.Join(err, ctx.Err())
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

// observe 只比较本次调用新增的图片，摘要不进入模型正文和历史。
func (l *Loop) observe(key invocation, status, text string, images []provider.Image) string {
	var fingerprints string
	for _, image := range images {
		digest := sha512.Sum384(image.Data)
		fingerprints += string(digest[:])
	}
	text, reached := l.repeats.observe(key, status, text, fingerprints)
	if reached {
		l.stopReason = ErrToolFailures
	}
	return text
}
