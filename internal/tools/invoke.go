package tools

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// summarize 先按来源脱敏再截断，供参数和结果摘要共用。
func (t Tool) summarize(raw string, limit int) string {
	if t.sanitize != nil {
		raw = t.sanitize(raw)
	}
	return SafeSummary(raw, limit)
}

// privateFile 避免文件正文和替换内容进入历史、日志与执行事件。
func (t Tool) privateFile() bool {
	return t.original == "agent/read_file" || t.original == "agent/apply_patch"
}

// ResultSummary 对钩子替换的正文沿用工具的脱敏与历史长度限制。
func (t Tool) ResultSummary(text string) string {
	if t.privateFile() {
		return ""
	}
	if t.mcp != nil {
		text = t.mcp.sanitize(text)
	}
	return t.summarize(text, resultSummaryLimit)
}

// callRecord 对已执行和跳过的调用使用相同的参数脱敏规则。
func (t Tool) callRecord(arguments json.RawMessage) agentmemory.ToolCallRecord {
	// 未展开的转发参数含二次编码的 JSON，摘要只读取目标名。
	args := string(arguments)
	if t.privateFile() {
		args = ""
	}
	if t.original == ForwardOperation {
		var target struct {
			Name string `json:"name"`
		}
		args = ""
		if json.Unmarshal(arguments, &target) == nil {
			args = target.Name
		}
	}
	return agentmemory.ToolCallRecord{Name: t.Definition.Name, OriginalName: t.original, ArgsSummary: t.summarize(args, argumentSummaryLimit)}
}

// Skipped 记录未执行的请求，跳过工具执行、回执和完成钩子。
func (t Tool) Skipped(run Events, arguments json.RawMessage, reason string) agentmemory.ToolCallRecord {
	record := t.callRecord(arguments)
	record.Status = records.StatusSkipped
	record.ResultSummary = t.ResultSummary(reason)
	if t.privateFile() {
		arguments = nil
	}
	run.Send(time.Now(), execution.Report{Stage: records.StageTool, Name: t.original, Status: records.StatusSkipped, Body: &execution.Body{Arguments: string(arguments), Result: reason}})
	return record
}

// invocationResult 汇总来源返回的载荷和副作用，失败时仍可携带部分结果。
type invocationResult struct {
	text, preview                string
	raw, details                 json.RawMessage
	deliveries                   []*message.SendResult
	images                       []provider.Image
	terminate, structuredFailure bool
}

// Invoke 执行一次已认领的请求，写回模型结果和失败，并保留部分投递及图片。
func (t Tool) Invoke(ctx context.Context, outcome *agent.ToolResult, denial error) (agentmemory.ToolCallRecord, []*message.SendResult, bool, []provider.Image) {
	// 1. 按原始调用生成安全摘要，拒绝的请求也保留开始记录。
	started := time.Now()
	arguments := outcome.Call.Arguments
	record := t.callRecord(arguments)
	events := records.From(ctx)
	toolName := fmt.Sprintf("Agent [%s] tool %q", events.LogSource(), record.OriginalName)
	if record.Name != record.OriginalName {
		toolName += fmt.Sprintf(" (%q)", record.Name)
	}
	slog.Debug(toolName+" started", "run_id", events.ID, "tool", record.Name, "original_tool", record.OriginalName, "status", records.StatusRunning, "duration_ms", int64(0), "args_summary", record.ArgsSummary, "result_summary", "")

	// 2. 拦截先于来源分派，每个来源只执行一次。
	var result invocationResult
	var failure error
	switch {
	case denial != nil:
		failure = denial
	case t.blocked:
		failure = errcode.PermissionDenied.New("tool requires an interactive actor")
	case t.Local != nil:
		result, failure = t.invokeLocal(ctx, arguments, t.approval(ctx, events))
	case t.mcp != nil:
		result, failure = t.invokeMCP(ctx, arguments, t.approval(ctx, events))
	default:
		result, failure = t.invokeCore(ctx, arguments, events, started)
	}

	// 3. 先保留完整回执，再分别生成模型正文、执行事件与历史摘要。
	record.DurationMs = time.Since(started).Milliseconds()
	raw := result.text
	if len(result.details) > 0 {
		raw = string(result.details)
	}
	if len(result.raw) > 0 {
		outcome.Raw = result.raw
	}
	outcome.Text = ToolResult(result.text, failure)
	if result.structuredFailure && failure == nil {
		// 保持结构化失败回执可解析，避免在 JSON 后追加错误文本。
		failure = errors.New(outcome.Text)
	}
	if t.mcp != nil {
		raw = t.mcp.sanitize(raw)
		outcome.Text = t.mcp.sanitize(outcome.Text)
	}
	if t.privateFile() {
		arguments = nil
		raw = ""
	}
	t.report(events, started, arguments, raw, result.preview, failure)
	record.Status = "ok"
	if failure != nil {
		code := errcode.Of(failure)
		outcome.Failure = &agent.Failure{Code: code.String(), Message: failure.Error()}
		record.Status = "error"
		if code == errcode.PermissionDenied {
			record.Status = "denied"
		}
	}
	if t.original == SearchOperation && failure == nil {
		record.ResultSummary = "tool search completed"
	} else {
		record.ResultSummary = t.ResultSummary(outcome.Text)
	}
	t.logResult(events.ID, toolName, record, outcome.Failure, result.structuredFailure, denial != nil || t.blocked)
	return record, result.deliveries, result.terminate, result.images
}

// invokeLocal 按内容块顺序收集图片和正文，仅成功的调用可以结束本轮。
func (t Tool) invokeLocal(ctx context.Context, arguments json.RawMessage, approve Approval) (invocationResult, error) {
	local, err := t.Local(ctx, approve, arguments)
	result := invocationResult{raw: local.StructuredContent, details: local.Details, structuredFailure: local.IsError, terminate: local.Terminate && !local.IsError && err == nil}
	for _, block := range local.Content {
		if block.Type == "image" {
			result.images = append(result.images, provider.Image{MediaType: block.MIMEType, Data: block.Data, Legend: block.Legend})
		} else {
			result.text += block.Text
		}
	}
	return result, err
}

// invokeCore 由 SDK 在调用内完成授权，平台与插件调用失败时仍返回已有回执。
func (t Tool) invokeCore(ctx context.Context, arguments json.RawMessage, events Events, started time.Time) (invocationResult, error) {
	// 1. 确认和实际调用沿用同一个操作键。
	var invoked toolapi.Result
	var id string
	if t.confirm {
		id = rand.Text()
		events.Send(started, execution.Report{Stage: records.StageConfirmation, Name: id, Status: records.StatusWaitingConfirmation})
	}
	model, failure := t.review(ctx, string(arguments), t.effect)
	if failure == nil {
		if t.source != nil {
			invoked.Content, failure = t.source.call(arguments, model)
		} else {
			invoked, failure = toolapi.InvokeApproved(ctx, t.original, arguments, model)
		}
	}

	// 2. SDK 将授权和执行合并返回，执行故障时无法单独判断确认结果。
	if t.confirm {
		status := approvalStatus(failure)
		if status == records.StatusFailed {
			status = "unknown"
		}
		events.Send(started, execution.Report{Stage: records.StageConfirmation, Name: id, Status: status})
	}

	return invocationResult{text: string(invoked.Content), raw: invoked.Content, deliveries: invoked.Deliveries, terminate: invoked.Terminate}, failure
}

// invokeMCP 授权后复核取消状态，同时保留协议错误、编码错误及工具失败回执。
func (t Tool) invokeMCP(ctx context.Context, arguments json.RawMessage, approve Approval) (out invocationResult, failure error) {
	if failure = approve(string(arguments), t.effect, false); failure != nil {
		return
	}
	if failure = ctx.Err(); failure != nil {
		return
	}
	result, err := t.mcp.call(ctx, &mcp.CallToolParams{Name: t.mcp.name, Arguments: arguments})
	failure = err
	if result != nil {
		for _, part := range result.Content {
			if image, ok := part.(*mcp.ImageContent); ok {
				out.preview = base64.StdEncoding.EncodeToString(image.Data)
				break
			}
		}
		encoded, encodeError := json.Marshal(result)
		failure = errors.Join(failure, encodeError)
		out.text = string(encoded)
		if result.IsError {
			failure = errors.Join(failure, errors.New("MCP tool returned isError"))
		}
	}
	return out, failure
}

// logResult 只记录安全摘要和失败类别，避免原始命令输出进入日志。
func (t Tool) logResult(runID, toolName string, record agentmemory.ToolCallRecord, failure *agent.Failure, structuredFailure, denied bool) {
	fields := []any{"run_id", runID, "tool", record.Name, "original_tool", record.OriginalName, "status", record.Status, "duration_ms", record.DurationMs, "args_summary", record.ArgsSummary, "result_summary", record.ResultSummary}
	if failure != nil {
		reason := failure.Code
		// 本地工具可能直接把命令输出作为错误，正文只记录失败类别。
		if structuredFailure {
			reason += " (tool reported an error)"
		} else if denied {
			reason += " (invocation denied)"
		} else if t.Local == nil {
			reason += " (remote invocation failed)"
		} else {
			reason += " (local execution failed)"
		}
		slog.Warn(fmt.Sprintf("%s failed after %dms: %s", toolName, record.DurationMs, reason), fields...)
	} else {
		slog.Info(fmt.Sprintf("%s completed in %dms", toolName, record.DurationMs), fields...)
	}
}

// ToolResult 保留完整成功载荷，失败时附上可识别的 Core 错误码及全部原因。
func ToolResult(content string, err error) string {
	if err == nil {
		return content
	}
	code := errcode.Of(err)
	if code == 0 {
		code = errcode.Unavailable
	}
	// SDK Error.Error 保留 code 与 safe_message；Join 错误也保留全部说明。
	detail := err.Error()
	prefix := code.String() + ": "
	detail = strings.TrimPrefix(detail, prefix)
	failure := "error: " + code.String() + ": " + detail
	if content != "" {
		return content + "\n" + failure
	}
	return failure
}
