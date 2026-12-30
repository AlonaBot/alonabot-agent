package models

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// snapshot 只序列化模型可见的请求，排除媒体载荷与协议私有重放材料。
func snapshot(req provider.Request) string {
	req.Messages = slices.Clone(req.Messages)
	for i := range req.Messages {
		m := &req.Messages[i]
		m.Images = nil
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			m.ToolCalls[j].Replay = nil
		}
	}
	return snapshotJSON(req)
}

// snapshotJSON 正文编码失败时仍上报请求状态和用量。
func snapshotJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		slog.Warn("Agent failed to encode the model snapshot", "error", err)
		return ""
	}
	return string(raw)
}

type chatProvider interface {
	Stream(context.Context, provider.Request, func(provider.Event) error) (provider.Result, error)
}

type attemptReporter interface {
	Send(time.Time, execution.Report)
}

// streamAttempt 在交付首个输出前记录延迟，回调失败也禁止重发。仅累计已进入 HTTP 客户端的请求。
func (call *requestRecord) streamAttempt(ctx context.Context, strategy chatProvider, current provider.Request, emit func(provider.Event) error, run attemptReporter, total *records.Totals) (provider.Result, bool, error) {
	// 1. 只统计进入 HTTP 客户端的尝试，未收到响应时状态码为零。
	var text strings.Builder
	var delivered bool
	result, err := strategy.Stream(call.wire.Context(ctx), current, func(event provider.Event) error {
		if !delivered && (event.Text != "" || event.ToolCall != nil || event.Media != nil) {
			call.attempt.FirstDeltaMS = new(time.Since(call.start).Milliseconds())
			delivered = true
		}
		text.WriteString(event.Text)
		if err := ctx.Err(); err != nil {
			return err
		}
		return emit(event)
	})
	if !call.wire.Sent {
		return result, delivered, err
	}

	// 2. 先固定请求结束时间，再构造脱敏快照并同步上报。
	report := call.report(result.Usage, err)
	report.Body.Response, report.Body.Reasoning, report.Body.Request = text.String(), result.Reasoning, snapshot(current)
	total.Add(report.Attempt)
	result.Total = &provider.Usage{InputTokens: total.InputTokens, OutputTokens: total.OutputTokens, ReasoningTokens: total.ReasoningTokens, CacheReadTokens: total.CacheReadTokens, CacheWriteTokens: total.CacheWriteTokens}
	run.Send(call.start, report)
	return result, delivered, err
}

// requestRecord 跟随一次模型调用，逐条补发向量时保留最后一次 HTTP 状态。
type requestRecord struct {
	start    time.Time
	wire     records.HTTP
	attempt  execution.Attempt
	cooldown bool
}

func (m *Model) startRequest(target *Model, index int, reason string) requestRecord {
	return requestRecord{start: time.Now(), cooldown: m.Provider.cooldown, attempt: execution.Attempt{
		TargetProvider: target.Provider.Name, TargetModel: target.Name, Provider: m.Provider.Name, Model: m.Name,
		KeyID: fmt.Sprintf("key-%d", index+1), FallbackReason: reason,
	}}
}

// report 在生成正文前固定耗时，保留失败请求已报告的用量。
func (c *requestRecord) report(u *provider.Usage, err error) execution.Report {
	end := time.Now()
	a, wire, start := &c.attempt, c.wire, c.start
	a.HTTPStatus = wire.Status
	a.RateLimited = wire.Status == http.StatusTooManyRequests
	body := &execution.Body{}
	e := execution.Report{Stage: records.StageModel, ID: rand.Text(), Status: records.Status(err), DurationMS: end.Sub(start).Milliseconds(), Attempt: a, Body: body}
	if err != nil {
		failure := provider.ClassifyError(err)
		e.ErrorCode = reasonCode(failure)
		body.Error = err.Error()
		if c.cooldown && failure.RetryAt.After(end) {
			a.CooldownMS = new(failure.RetryAt.Sub(end).Milliseconds())
		}
	}
	if u != nil {
		a.InputTokens, a.OutputTokens = u.InputTokens, u.OutputTokens
		a.ReasoningTokens, a.CacheReadTokens, a.CacheWriteTokens = u.ReasoningTokens, u.CacheReadTokens, u.CacheWriteTokens
	}
	return e
}

// requestRun 沿用本轮记录，独立服务调用在父调用返回前完成上报。
func (s *Registry) requestRun(ctx context.Context) *records.Run {
	if run := records.From(ctx); run != nil {
		return run
	}
	return records.New(ctx, "", "", s.Sanitize)
}

// reasonCode 将供应商限流分类映射为执行记录原因码。
func reasonCode(report provider.ErrorReport) string {
	if report.Category == provider.ErrorRateLimit {
		return "rate_limited"
	}
	return string(report.Category)
}
