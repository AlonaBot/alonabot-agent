package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
)

// recordedRequests 串行保存脚本化 Provider 收到的请求体。
type recordedRequests struct {
	sync.Mutex
	requests []map[string]any
}

// add 在锁内追加一个请求体。
func (r *recordedRequests) add(request map[string]any) {
	r.Lock()
	defer r.Unlock()
	r.requests = append(r.requests, request)
}

// last 在锁内返回最近一次请求体，避免调用方读取已被替换的切片头。
func (r *recordedRequests) last(t *testing.T) map[string]any {
	t.Helper()
	r.Lock()
	defer r.Unlock()
	if len(r.requests) == 0 {
		t.Fatal("no provider request was recorded")
	}
	return r.requests[len(r.requests)-1]
}

// scriptedMode 串行保存脚本化 Provider 的响应模式。
type scriptedMode struct {
	sync.Mutex
	rateLimited bool
}

// TestThinkingLevelCommand 经真实 Core 与脚本化 Provider 验证 /think 的查看、选择、重置、跨重置保留与回退等级。
func TestThinkingLevelCommand(t *testing.T) {
	// 1. Provider 记录每个请求体，按模式返回成功流，或让主模型返回可重试的 429。
	recorded := &recordedRequests{}
	mode := &scriptedMode{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		recorded.add(request)
		mode.Lock()
		rateLimited := mode.rateLimited
		mode.Unlock()
		if rateLimited && request["model"] == "primary-id" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit reached"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"id": "scripted", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "plain reply"}, "finish_reason": nil}}})
		end, _ := json.Marshal(map[string]any{"id": "scripted", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk, end); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	p := agent.New()
	configuration, _ := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "max_attempts": 1, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models": []any{
			map[string]any{"name": "primary", "provider": "scripted", "model": "primary-id", "type": "chat", "max_output_tokens": 1024, "reasoning_levels": []string{"medium", "high", "max"}, "reasoning_default": "medium"},
			map[string]any{"name": "backup", "provider": "scripted", "model": "backup-id", "type": "chat", "max_output_tokens": 1024, "reasoning_levels": []string{"low", "high"}, "reasoning_default": "low"},
		},
		"chat_model":           "primary",
		"fallback_chat_models": []string{"backup"},
	})
	h := plugintest.New(t).
		Plugin(p).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	owner := plugintest.User{ID: "owner"}
	chat := plugintest.Private(owner.ID)

	// 2. 未选择等级时展示模型默认值与可选项，未声明的等级被拒绝并列出可选项。
	h.Text(chat, owner, "/think").RequireReply(t, "primary thinking level: medium. Available: medium, high, max")
	h.Text(chat, owner, "/think low").RequireReply(t, "Unknown thinking level: low. Available: medium, high, max")

	// 3. 选择的等级进入请求参数，/new 清除历史后仍然生效。
	h.Text(chat, owner, "/think high").RequireReply(t, "Thinking level for primary is now high.")
	h.Text(chat, owner, "/ask hello").RequireReply(t, "plain reply")
	if level := recorded.last(t)["reasoning_effort"]; level != "high" {
		t.Fatalf("selected reasoning effort = %v, want high", level)
	}
	h.Text(chat, owner, "/new")
	h.Text(chat, owner, "/ask again").RequireReply(t, "plain reply")
	if level := recorded.last(t)["reasoning_effort"]; level != "high" {
		t.Fatalf("reasoning effort after /new = %v, want high", level)
	}

	// 4. reset 恢复模型默认值，后续请求重新携带默认等级。
	h.Text(chat, owner, "/think reset").RequireReply(t, "Restored the default thinking level for primary: medium")
	h.Text(chat, owner, "/think").RequireReply(t, "primary thinking level: medium. Available: medium, high, max")
	h.Text(chat, owner, "/ask third").RequireReply(t, "plain reply")
	if level := recorded.last(t)["reasoning_effort"]; level != "medium" {
		t.Fatalf("reasoning effort after reset = %v, want medium", level)
	}

	// 5. 主模型被限流时回退到备用模型，并使用备用模型自己的默认等级。
	mode.Lock()
	mode.rateLimited = true
	mode.Unlock()
	h.Text(chat, owner, "/think max").RequireReply(t, "Thinking level for primary is now max.")
	h.Text(chat, owner, "/ask fallback").RequireReply(t, "plain reply")
	last := recorded.last(t)
	if last["model"] != "backup-id" || last["reasoning_effort"] != "low" {
		t.Fatalf("fallback request = model %v effort %v, want backup-id/low", last["model"], last["reasoning_effort"])
	}
}
