package agent_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
)

// TestModelServices 经真实 Core、调用方插件与 Provider 验证无密钥请求、指定维度的批量向量和流交付。
func TestModelServices(t *testing.T) {
	// 1. 脚本化 Provider 返回乱序向量及两段文本。
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.Header["Authorization"]; present {
			t.Error("keyless request sent an authorization header")
		}
		if r.URL.Path == "/systemone" {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			if bytes.Contains(raw, []byte(`"ticket"`)) {
				if !bytes.Contains(raw, []byte(`"ticket":9007199254740993`)) || !bytes.Contains(raw, []byte(`"token":"business"`)) {
					t.Error("object state was modified")
				}
				_, _ = io.WriteString(w, `{"answers":{"red":{"type":"noul","noul":0}}}`)
				return
			}
			var request struct {
				State []struct {
					Text  string
					Image struct{ URL string } `json:"image_url"`
				}
			}
			if err := json.Unmarshal(raw, &request); err != nil || len(request.State) != 2 || request.State[0].Text != "colors" || !strings.HasPrefix(request.State[1].Image.URL, "data:image/") {
				t.Errorf("decision media: %v %v", request, err)
			}
			_, _ = io.WriteString(w, `{"answers":{"red":{"type":"noul","noul":1},"blue":{"type":"refusal"}},"usage":{"input_tokens":12}}`)
			return
		}
		var request struct {
			Dimensions int
			Input      []string
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/embeddings" {
			if request.Dimensions != 2 {
				t.Errorf("embedding dimensions = %d, want 2", request.Dimensions)
			}
			if !reflect.DeepEqual(request.Input, []string{"first", "second"}) {
				t.Errorf("embedding inputs = %v", request.Input)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":2}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, text := range []string{"hel", "lo"} {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": text}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	t.Cleanup(upstream.Close)

	configuration, err := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024},
			map[string]any{"name": "vision", "provider": "scripted", "model": "vision-id", "type": "decision", "decision_image_input": true},
			map[string]any{"name": "vectors", "provider": "scripted", "model": "embed-id", "type": "embedding", "dimensions": 2},
		},
		"chat_model": "chat", "embedding_model": "vectors",
	})
	if err != nil {
		t.Fatal(err)
	}

	h := startModelCaller(t, string(configuration))
	from := time.Now().UnixMilli()
	h.private("owner").say("/modelservices").RequireReply(t, "model services passed")
	requireModelUsage(t, h, from, "vision", 2, 12)
	requireModelUsage(t, h, from, "vectors", 1, 2)
}

// TestLegacyProviderConfig 由 Core 加载旧配置，向真实本地上游核对密钥迁移和已有密钥优先级。
func TestLegacyProviderConfig(t *testing.T) {
	for _, tc := range []struct{ name, kind, keys, want string }{
		{"legacy", "custom", `"api_key":"first"`, "first"},
		{"existing", "openai", `"api_key":"old","api_keys":[{"key":"new"}]`, "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "Bearer "+tc.want {
					t.Errorf("provider authorization=%q", got)
				}
				answer(w, "configured")
			})
			t.Cleanup(upstream.Close)
			config := fmt.Sprintf(`{"max_attempts":5,"providers":[
                {"ollama":{"name":"local","base_url":%[1]q,"api_key":"","max_attempts":2}},
                {%[2]q:{"name":"scripted","protocol":"openai-compatible","base_url":%[1]q,%[3]s}}
            ],"models":[{"name":"chat","model":"chat","provider":"scripted","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL, tc.kind, tc.keys)
			h := startAgent(t, config)
			h.private("owner").say("/ask hello").RequireReply(t, "configured")
			requireMigratedProviders(t, h)
		})
	}
}

// requireMigratedProviders 经 Core 配置页核实旧字段移除、空密钥及供应商重试预算。
func requireMigratedProviders(t *testing.T, h management) {
	t.Helper()
	var config struct {
		Active struct {
			MaxAttempts json.RawMessage `json:"max_attempts"`
			Providers   []map[string]struct {
				Attempts int               `json:"max_attempts"`
				Legacy   json.RawMessage   `json:"api_key"`
				Keys     []json.RawMessage `json:"api_keys"`
			}
		}
	}
	if err := json.Unmarshal(h.manage(http.MethodGet, "/api/v1/plugins/alonabot-agent-official/config", nil), &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Active.MaxAttempts) != 0 || len(config.Active.Providers) != 2 {
		t.Fatalf("global budget=%s, providers=%d", config.Active.MaxAttempts, len(config.Active.Providers))
	}
	for _, entry := range config.Active.Providers {
		for kind, provider := range entry {
			attempts, keys := 5, 1
			if kind == "ollama" {
				attempts, keys = 2, 0
			}
			if provider.Legacy != nil || provider.Attempts != attempts || len(provider.Keys) != keys {
				t.Errorf("%s: legacy key=%t attempts=%d keys=%d", kind, provider.Legacy != nil, provider.Attempts, len(provider.Keys))
			}
		}
	}
}

// compressionConfig 使用独立的小窗口摘要模型，空提示词保留内置指令。
func compressionConfig(t *testing.T, endpoint, prompt string) string {
	t.Helper()
	settings := map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": endpoint, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024, "context_window": 100000},
			map[string]any{"name": "small", "provider": "scripted", "model": "small", "type": "chat", "max_output_tokens": 512, "context_window": 4096},
		}, "chat_model": "chat", "compression_model": "small",
	}
	if prompt != "" {
		settings["compression_prompt"] = prompt
	}
	configuration, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return string(configuration)
}

type conversationHistory interface {
	conversationKey() string
	history(string) []byte
}

// requireCompaction 在发起下一轮前核实手动压缩确实新增了覆盖历史的摘要。
func requireCompaction(t *testing.T, h conversationHistory, compact func() string, summary string) {
	t.Helper()
	key := h.conversationKey()
	checkpoint := func() uint64 {
		var entries []struct {
			Content     string
			Compression *struct {
				Through uint64 `json:"through_sequence"`
			}
		}
		if err := json.Unmarshal(h.history(key), &entries); err != nil {
			t.Fatal(err)
		}
		var through uint64
		for _, entry := range entries {
			if entry.Compression != nil && strings.Contains(entry.Content, summary) {
				through = max(through, entry.Compression.Through)
			}
		}
		return through
	}
	before := checkpoint()
	reply := compact()
	if after := checkpoint(); after <= before {
		t.Fatalf("manual compaction did not advance checkpoint (%d -> %d), reply=%q", before, after, reply)
	}
}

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
	t.Cleanup(upstream.Close)

	h := startHistory(t, compressionConfig(t, upstream.URL, ""), false)
	from := time.Now().UnixMilli()
	owner := h.group("compression", "owner")
	original := "marker-0 " + strings.Repeat("original detail ", 1500)
	owner.say("/ask "+original).RequireReply(t, "answer")
	for i := 1; i < 3; i++ {
		owner.say(fmt.Sprintf("/ask marker-%d %s", i, strings.Repeat("important detail ", 1500))).RequireReply(t, "answer")
	}
	requireCompaction(t, h, func() string { return singleText(t, owner.say("/compact retain marker-0")) }, "Earlier context: preserve marker-0")
	for i := 3; i < 10; i++ {
		owner.say(fmt.Sprintf("/ask marker-%d %s", i, strings.Repeat("important detail ", 1500))).RequireReply(t, "answer")
	}

	// 2. 下一轮从 Core 重建压缩视图；原始正文与检查点都留在 Core 历史中。
	owner.say("/ask continue").RequireReply(t, "answer")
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
			if strings.Contains(string(body), "(speaker_id=") {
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
	if raw := h.history(h.conversationKey()); !bytes.Contains(raw, []byte(original)) || !bytes.Contains(raw, []byte("Earlier context: preserve marker-0")) {
		t.Fatal("original text or compression checkpoint missing from storage")
	}
	requireModelUsage(t, h, from, "small", smallCalls, expectedSmallInputTokens)

	// 3. 清空删除原文与摘要；后续请求只携带新会话输入。
	owner.say("/new")
	owner.say("/ask fresh").RequireReply(t, "answer")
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
	t.Cleanup(upstream.Close)

	h := startHistory(t, compressionConfig(t, upstream.URL, customPrompt), false)
	owner := h.group("compression-custom", "owner")
	for i := 0; i < 3; i++ {
		owner.say(fmt.Sprintf("/ask turn-%d %s", i, strings.Repeat("detail ", 1000))).RequireReply(t, "answer")
	}
	requireCompaction(t, h, func() string { return singleText(t, owner.say("/compact keep-id-42")) }, "custom summary")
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
func requireModelUsage(t *testing.T, h management, from int64, model string, requests, input int) {
	t.Helper()
	var usage struct {
		Groups map[string][]execution.ModelTotals `json:"groups"`
	}
	path := fmt.Sprintf("/api/v1/usage?from=%d&to=%d&model=%s&group_by=model", from, time.Now().UnixMilli()+1, url.QueryEscape(model))
	if err := json.Unmarshal(h.manage(http.MethodGet, path, nil), &usage); err != nil {
		t.Fatal(err)
	}
	models := usage.Groups["model"]
	if len(models) != 1 || models[0].Model != model || models[0].Requests != int64(requests) || models[0].Tokens.Input != int64(input) {
		t.Fatalf("Core usage for %s = %+v, want %d requests and %d input tokens", model, models, requests, input)
	}
}
