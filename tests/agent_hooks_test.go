//go:build unix

package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
)

// TestAgentHooks 经真实 Core 验证语义记忆注入、重入和投递结果。
func TestAgentHooks(t *testing.T) {
	// 1. 捕获模型的两轮输入，向量服务为钩子提供语义检索结果。
	var mu sync.Mutex
	var requests []json.RawMessage
	embeddings := 0
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/embeddings" {
			embeddings++
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,2]}]}`)
			return
		}
		requests = append(requests, body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	defer upstream.Close()
	p := agent.New()
	caller := modelservicecaller.New()
	configuration, err := json.Marshal(map[string]any{
		"providers":  []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models":     []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024}, map[string]any{"name": "vectors", "provider": "scripted", "model": "embed-id", "type": "embedding"}},
		"chat_model": "chat", "embedding_model": "vectors", "memory_enabled": true, "tool_search": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 通过夹具登记钩子，观察语义查询和轮次结果。
	var outcomes []hook.RunOutcome
	var personas []string
	beforeRequest := func(c *sdk.AgentHookContext, in hook.RequestInput) (hook.RequestPatch, error) {
		mu.Lock()
		personas = append(personas, in.Request.Persona)
		mu.Unlock()
		if _, ok := in.Injection("alonabot-agent-official", "memory"); !ok {
			return hook.RequestPatch{}, fmt.Errorf("agent memory injection is missing")
		}
		vectors, err := modelservicecaller.Embed(c, embedapi.Request{Inputs: []string{"semantic query"}})
		if err != nil {
			return hook.RequestPatch{}, err
		}
		if len(vectors.Vectors) != 1 {
			return hook.RequestPatch{}, fmt.Errorf("unexpected vectors: %+v", vectors)
		}
		mu.Lock()
		first := len(personas) == 1
		mu.Unlock()
		if first {
			if !in.Meta.InjectionPositions {
				return hook.RequestPatch{}, fmt.Errorf("missing injection position support")
			}
			return hook.RequestPatch{Injections: []hook.InjectionChange{
				{Op: hook.Upsert, Scope: hook.Run, Key: "memory", Text: "semantic-memory-only-this-run"},
				{Op: hook.Upsert, Scope: hook.Run, Key: "reference", Position: hook.Turn, Text: "turn-reference"},
				{Op: hook.Upsert, Scope: hook.Request, Key: "live", Position: hook.RequestEnd, Text: "request-live"},
			}}, nil
		}
		return hook.RequestPatch{}, nil
	}
	afterRun := func(c *sdk.AgentHookContext, in hook.RunOutcome) error {
		mu.Lock()
		defer mu.Unlock()
		outcomes = append(outcomes, in)
		return nil
	}
	modelservicecaller.RegisterHooks(caller, beforeRequest, afterRun)
	h := plugintest.New(t).
		Plugin(p).
		Plugin(caller).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	user := plugintest.User{ID: "owner"}
	for _, text := range []string{"first", "second"} {
		reply := h.Text(plugintest.Private(user.ID), user, "/ask "+text)
		for _, outcome := range reply.Outcomes {
			if outcome.Err != nil {
				t.Fatal(outcome.Err)
			}
		}
	}

	// 3. 核对插件段落位置与有效期；长期历史和投递回执保留原始事实。
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || len(outcomes) != 2 || len(personas) != 2 || embeddings != 2 {
		t.Fatalf("requests=%d outcomes=%d hooks=%d embeddings=%d", len(requests), len(outcomes), len(personas), embeddings)
	}
	var first, second struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(requests[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(requests[1], &second); err != nil {
		t.Fatal(err)
	}
	if len(first.Messages) == 0 || first.Messages[0].Role != "system" || !strings.Contains(first.Messages[0].Content, "semantic-memory-only-this-run") {
		t.Fatalf("first messages: %s", requests[0])
	}
	for _, request := range requests {
		if strings.Contains(string(request), "Reply to the current speaker") {
			t.Error("unexpected group speaker reminder in private chat")
		}
	}
	if strings.Contains(first.Messages[0].Content, "turn-reference") || strings.Contains(first.Messages[0].Content, "request-live") {
		t.Fatal("reference material entered system prompt")
	}
	if len(first.Messages) < 2 || len(second.Messages) < 2 || second.Messages[1].Role != "user" {
		t.Fatal("missing user message or replay")
	}
	original, _, found := strings.Cut(first.Messages[1].Content, "\n\n")
	if !found || !strings.HasSuffix(original, "\nfirst") || second.Messages[1].Content != original+"\n[End of external history message]" {
		t.Fatalf("user input changed during replay: %q -> %q", first.Messages[1], second.Messages[1])
	}
	body := string(requests[0])
	turn, end := strings.Index(body, "turn-reference"), strings.Index(body, "request-live")
	if turn < 0 || end <= turn || strings.Index(body, currentTimePrefix) <= end {
		t.Fatalf("incorrect position: %s", body)
	}
	if strings.Contains(string(requests[1]), "turn-reference") || strings.Contains(string(requests[1]), "request-live") || strings.Contains(string(requests[1]), "semantic-memory-only-this-run") {
		t.Fatalf("injection leaked into second run: %s", requests[1])
	}
	if personas[0] != "You are AlonaBot, a helpful assistant. Reply in the user's language and keep answers concise." || !strings.HasPrefix(first.Messages[0].Content, personas[0]+"\n\n") || personas[0] != personas[1] {
		t.Fatalf("unexpected original personas: %q", personas)
	}
	for i, out := range outcomes {
		if !out.HistoryWritten || len(out.Inputs) != 1 || out.Inputs[0].Text != []string{"first", "second"}[i] || out.Inputs[0].Message == "" || len(out.Deliveries) != 1 || len(out.Deliveries[0].Messages) == 0 || out.Deliveries[0].Text != "hello" || out.Failure != nil {
			t.Fatalf("run outcome: %+v", out)
		}
	}
}
