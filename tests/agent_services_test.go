package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
)

// TestModelServices 经真实 Core、调用方插件与 Provider 验证无密钥请求、指定维度的批量向量、流交付和记忆关闭。
func TestModelServices(t *testing.T) {
	// 1. 脚本化 Provider 返回乱序向量及两段文本，并捕获对话工具。
	var mu sync.Mutex
	var tools json.RawMessage // 由 Provider Handler 写入，主测试读取时持锁。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.Header["Authorization"]; present {
			t.Error("keyless request sent an authorization header")
		}
		var request struct {
			Dimensions int
			Input      []string
			Tools      json.RawMessage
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
		mu.Lock()
		tools = request.Tools
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, text := range []string{"hel", "lo"} {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": text}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	p := agent.New()
	configuration, err := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024},
			map[string]any{"name": "vectors", "provider": "scripted", "model": "embed-id", "type": "embedding", "dimensions": 2},
		},
		"chat_model": "chat", "embedding_model": "vectors", "memory_enabled": false, "tool_search": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 独立调用方通过 SDK 发起模型服务调用，核对交付与最终结果。
	caller := modelservicecaller.New()
	modelservicecaller.RegisterBeforeRun(caller, func(_ *sdk.AgentHookContext, in hook.RunInput) (hook.RunPatch, error) {
		return hook.RunPatch{Skip: in.Metadata["mode"] == "silent"}, nil
	})
	caller.Command("retained").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		handle, err := modelservicecaller.Run(c, turn.Request{Input: message.Chain{message.Text("quiet")}, Metadata: map[string]string{"mode": "silent"}})
		if err != nil {
			return nil, err
		}
		first, err := handle.Result(c)
		if err != nil {
			return nil, err
		}
		restored, err := modelservicecaller.Get(c, handle.ID())
		if err != nil {
			return nil, err
		}
		status, err := restored.Events(c, func(turn.Event) error { return fmt.Errorf("unexpected replay") })
		if err != nil {
			return nil, err
		}
		cancelled, err := restored.Cancel(c)
		if err != nil {
			return nil, err
		}
		second, err := restored.Result(c)
		if err != nil {
			return nil, err
		}
		if status != turn.Silent || cancelled != status || first.Status != status || !reflect.DeepEqual(first, second) {
			return nil, fmt.Errorf("events=%s cancel=%s results=%+v, %+v", status, cancelled, first, second)
		}
		return message.Text("turn retained"), nil
	})
	caller.Command("modelservices").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		embedded, err := modelservicecaller.Embed(c, embedapi.Request{Inputs: []string{"first", "second"}})
		if err != nil {
			return nil, err
		}
		if embedded.Model != "vectors" || !reflect.DeepEqual(embedded.Vectors, [][]float32{{1, 2}, {3, 4}}) || embedded.InputTokens == nil || *embedded.InputTokens != 2 {
			return nil, fmt.Errorf("unexpected embeddings: %+v", embedded)
		}
		var text strings.Builder
		var sequence uint64
		var requestID string
		response, err := modelservicecaller.GenerateStream(c, llm.Request{Messages: []llm.Message{{Role: "user", Text: "hello"}}}, func(delta llm.Delta) error {
			if delta.Sequence != sequence || delta.RequestID == "" || requestID != "" && requestID != delta.RequestID {
				return fmt.Errorf("unexpected delta: %+v", delta)
			}
			requestID = delta.RequestID
			sequence++
			text.WriteString(delta.Text)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if sequence != 2 || response.Text != text.String() || response.Text != "hello" || response.Model != "chat" {
			return nil, fmt.Errorf("unexpected stream: %+v, deltas=%d", response, sequence)
		}
		return message.Text("model services passed"), nil
	})
	h := plugintest.New(t).
		Plugin(p).
		Plugin(caller).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	from := time.Now().UnixMilli()
	user := plugintest.User{ID: "owner"}
	h.Text(plugintest.Private(user.ID), user, "/modelservices").RequireReply(t, "model services passed")
	requireModelUsage(t, h, from, "vectors", 1, 2)
	h.Text(plugintest.Private(user.ID), user, "/retained").RequireReply(t, "turn retained")

	// 3. 配置文件关闭内置记忆后，真实对话工具目录中没有 Memory。
	reply := h.Text(plugintest.Private(user.ID), user, "/ask hello")
	for _, outcome := range reply.Outcomes {
		if outcome.Err != nil {
			t.Fatalf("conversation failed: %v", outcome.Err)
		}
	}
	if len(reply.Sends) == 0 || reply.Sends[len(reply.Sends)-1].Text() != "hello" {
		t.Fatalf("conversation sends = %+v, want final text %q", reply.Sends, "hello")
	}
	mu.Lock()
	defer mu.Unlock()
	var definitions []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(tools, &definitions); err != nil {
		t.Fatal(err)
	}
	if len(definitions) == 0 {
		t.Fatal("tool definitions are missing")
	}
	for _, definition := range definitions {
		if definition.Function.Name == "Memory" {
			t.Fatalf("Memory is present while disabled: %s", tools)
		}
	}
}
