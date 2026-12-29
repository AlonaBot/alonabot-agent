package agent_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestContextCompression 经真实 Core、会话存储和 Agent 验证摘要、复用、原文保留与清空主路径。
func TestContextCompression(t *testing.T) {
	// 1. 小容量摘要模型逐批归纳；对话模型保持正常回复。
	var mu sync.Mutex
	var requests []map[string]any
	var smallInputTokens int
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// 按实际消息和工具定义每两字节约一 token 回报用量，保持校准与输入规模一致。
		input, err := json.Marshal(map[string]any{"messages": request["messages"], "tools": request["tools"]})
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		promptTokens := (len(input) + 1) / 2
		content := "answer"
		mu.Lock()
		requests = append(requests, request)
		if request["model"] == "small" {
			content = "Earlier context: preserve marker-0 and continue the original task."
			smallInputTokens += promptTokens
		}
		mu.Unlock()
		chunk, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": promptTokens, "completion_tokens": 5}})
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	p := agent.New()
	configuration, err := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024, "context_window": 100000},
			map[string]any{"name": "small", "provider": "scripted", "model": "small", "type": "chat", "max_output_tokens": 512, "context_window": 4096},
		}, "chat_model": "chat", "compression_model": "small",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := plugintest.New(t).
		Plugin(p).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	from := time.Now().UnixMilli()
	chat, owner := plugintest.Group("compression"), plugintest.User{ID: "owner"}
	original := "marker-0 " + strings.Repeat("original detail ", 1500)
	h.Text(chat, owner, "/ask "+original).RequireReply(t, "answer")
	for i := 1; i < 3; i++ {
		h.Text(chat, owner, fmt.Sprintf("/ask marker-%d %s", i, strings.Repeat("important detail ", 1500))).RequireReply(t, "answer")
	}
	manual := h.Text(chat, owner, "/compact retain marker-0")
	if len(manual.Sends) == 0 || !strings.Contains(manual.Sends[0].Text(), "Context processed") {
		t.Fatalf("manual compaction failed: %+v", manual)
	}
	for i := 3; i < 10; i++ {
		h.Text(chat, owner, fmt.Sprintf("/ask marker-%d %s", i, strings.Repeat("important detail ", 1500))).RequireReply(t, "answer")
	}

	// 2. 下一轮从 Core 重建压缩视图；原始正文与检查点都留在 Core 历史中。
	h.Text(chat, owner, "/ask continue").RequireReply(t, "answer")
	mu.Lock()
	last, err := json.Marshal(requests[len(requests)-1]["messages"])
	smallCalls, focused := 0, false
	for _, request := range requests {
		if request["model"] == "small" {
			smallCalls++
			body, marshalErr := json.Marshal(request["messages"])
			if marshalErr != nil {
				t.Error(marshalErr)
			}
			if strings.Contains(string(body), "Reply to the current speaker") {
				t.Error("group speaker reminder leaked into compression input")
			}
			focused = focused || strings.Contains(string(body), "retain marker-0")
		}
	}
	expectedSmallInputTokens := smallInputTokens
	mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if smallCalls < 2 || !focused || !strings.Contains(string(last), "Earlier conversation summary") {
		t.Fatalf("summary not reused: calls=%d focused=%v messages=%s", smallCalls, focused, last)
	}
	var directory []struct {
		Entries int `json:"entries"`
	}
	getManagement(t, h, "/api/v1/plugins/alonabot-agent-official/conversations", &directory)
	// 11 轮问答各两条，压缩只追加检查点，不删原文。
	if len(directory) != 1 || directory[0].Entries < 11*2+2 {
		t.Fatalf("stored history lost original or checkpoints: %+v", directory)
	}
	requireModelUsage(t, h, from, "small", smallCalls, expectedSmallInputTokens)

	// 3. 清空删除原文与摘要；后续请求只携带新会话输入。
	h.Text(chat, owner, "/new")
	h.Text(chat, owner, "/ask fresh").RequireReply(t, "answer")
	mu.Lock()
	last, err = json.Marshal(requests[len(requests)-1]["messages"])
	mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(last), "marker-0") || strings.Contains(string(last), "Earlier conversation summary") {
		t.Fatalf("reset retained previous context: %s", last)
	}
}

// TestCompressionPromptReplacesBuiltin 验证自定义 compression_prompt 替换内置摘要指令，同时仍附加手动压缩重点。
func TestCompressionPromptReplacesBuiltin(t *testing.T) {
	const customPrompt = "CUSTOM_COMPACT_PROMPT_ONLY"
	var mu sync.Mutex
	var summarySystemPrompts []string
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		content := "answer"
		if request["model"] == "small" {
			content = "custom summary"
			if msgs, ok := request["messages"].([]any); ok && len(msgs) > 0 {
				if sys, ok := msgs[0].(map[string]any); ok {
					if text, ok := sys["content"].(string); ok {
						mu.Lock()
						summarySystemPrompts = append(summarySystemPrompts, text)
						mu.Unlock()
					}
				}
			}
		}
		chunk, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 5}})
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	p := agent.New()
	configuration, err := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024, "context_window": 100000},
			map[string]any{"name": "small", "provider": "scripted", "model": "small", "type": "chat", "max_output_tokens": 512, "context_window": 4096},
		},
		"chat_model":         "chat",
		"compression_model":  "small",
		"compression_prompt": customPrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := plugintest.New(t).Plugin(p).Config(p, string(configuration)).Admin("owner").AllowedInstances(p).Start()
	chat, owner := plugintest.Group("compression-custom"), plugintest.User{ID: "owner"}
	for i := 0; i < 3; i++ {
		h.Text(chat, owner, fmt.Sprintf("/ask turn-%d %s", i, strings.Repeat("detail ", 1000))).RequireReply(t, "answer")
	}
	manual := h.Text(chat, owner, "/compact keep-id-42")
	if len(manual.Sends) == 0 || !strings.Contains(manual.Sends[0].Text(), "Context processed") {
		t.Fatalf("manual compaction failed: %+v", manual)
	}
	mu.Lock()
	prompts := append([]string(nil), summarySystemPrompts...)
	mu.Unlock()
	if len(prompts) == 0 {
		t.Fatal("expected at least one summary request")
	}
	for _, sys := range prompts {
		if !strings.HasPrefix(sys, customPrompt) {
			t.Fatalf("expected custom prompt to replace built-in instructions, got: %q", sys)
		}
		if strings.Contains(sys, "Summarize the supplied conversation records") {
			t.Fatalf("built-in summary instructions leaked alongside custom prompt: %q", sys)
		}
		if !strings.Contains(sys, "keep-id-42") {
			t.Fatalf("manual compaction focus missing from system prompt: %q", sys)
		}
	}
}

// requireModelUsage 逐模型核对真实 Core 在本次调用期间保存的请求数和输入用量。
func requireModelUsage(t *testing.T, h *plugintest.Harness, from int64, model string, requests, input int) {
	t.Helper()
	var usage struct {
		Groups map[string][]execution.ModelTotals `json:"groups"`
	}
	path := fmt.Sprintf("/api/v1/usage?from=%d&to=%d&model=%s&group_by=model", from, time.Now().UnixMilli()+1, url.QueryEscape(model))
	getManagement(t, h, path, &usage)
	models := usage.Groups["model"]
	if len(models) != 1 || models[0].Model != model || models[0].Requests != int64(requests) || models[0].Tokens.Input != int64(input) {
		t.Fatalf("Core usage for %s = %+v, want %d requests and %d input tokens", model, models, requests, input)
	}
}

func getManagement(t *testing.T, h *plugintest.Harness, path string, result any) {
	t.Helper()
	client := h.DebugClient()
	request, err := http.NewRequest(http.MethodGet, client.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = client.Host
	request.Header.Set("Authorization", "Bearer "+client.Token)
	if strings.HasPrefix(path, "/plugins/") {
		request.Header.Set("X-Alonabot-Page-Component", "alonabot-agent-official")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	})
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, response.StatusCode, body)
	}
	if err := json.Unmarshal(body, result); err != nil {
		t.Fatal(err)
	}
}
