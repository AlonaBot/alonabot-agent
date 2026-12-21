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

// snapshot 只序列化模型可见的请求，排除图片载荷与协议私有重放材料。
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
	raw, err := json.Marshal(req)
	if err != nil {
		slog.Warn("Agent failed to encode the model request snapshot", "error", err)
		return ""
	}
	return string(raw)
}

// streamAttempt 转发正文和工具调用，记录首个事件的延迟、部分响应和本次用量，并更新请求累计用量。
func (m *Model) streamAttempt(ctx context.Context, run *records.Run, target *Model, index int, reason string, current provider.Request, emit func(provider.Event) error, total *records.Totals) (provider.Result, error) {
	// 1. 只统计进入 HTTP 客户端的尝试，未收到响应时状态码为零。
	var wire records.HTTP
	var text strings.Builder
	start := time.Now()
	a := &execution.Attempt{TargetProvider: target.Provider.Name, TargetModel: target.Name, Provider: m.Provider.Name, Model: m.Name, KeyID: fmt.Sprintf("key-%d", index+1), FallbackReason: reason}
	id := rand.Text()
	result, err := m.Provider.keys[index].strategy.Stream(wire.Context(ctx), current, func(event provider.Event) error {
		if a.FirstDeltaMS == nil && (event.Text != "" || event.ToolCall != nil) {
			a.FirstDeltaMS = new(time.Since(start).Milliseconds())
		}
		text.WriteString(event.Text)
		return emit(event)
	})
	if !wire.Sent {
		return result, err
	}

	// 2. 先固定请求结束时间，再构造脱敏快照并同步上报。
	end := time.Now()
	a.HTTPStatus = wire.Status
	a.RateLimited = wire.Status == http.StatusTooManyRequests
	body := &execution.Body{Response: text.String(), Reasoning: result.Reasoning, Request: snapshot(current)}
	e := execution.Report{Stage: "model", ID: id, Status: records.Status(err), DurationMS: end.Sub(start).Milliseconds(), Attempt: a, Body: body}
	if err != nil {
		failure := provider.ClassifyError(err)
		e.ErrorCode = reasonCode(failure)
		body.Error = err.Error()
		if m.Provider.cooldown && failure.RetryAt.After(end) {
			a.CooldownMS = new(failure.RetryAt.Sub(end).Milliseconds())
		}
	}
	if u := result.Usage; u != nil {
		a.InputTokens, a.OutputTokens = u.InputTokens, u.OutputTokens
		a.ReasoningTokens, a.CacheReadTokens, a.CacheWriteTokens = u.ReasoningTokens, u.CacheReadTokens, u.CacheWriteTokens
	}
	total.Add(a)
	result.Total = &provider.Usage{InputTokens: total.InputTokens, OutputTokens: total.OutputTokens, ReasoningTokens: total.ReasoningTokens, CacheReadTokens: total.CacheReadTokens, CacheWriteTokens: total.CacheWriteTokens}
	run.Send(start, e)
	return result, err
}

// reasonCode 将供应商限流分类映射为执行记录原因码。
func reasonCode(report provider.ErrorReport) string {
	if report.Category == provider.ErrorRateLimit {
		return "rate_limited"
	}
	return string(report.Category)
}
