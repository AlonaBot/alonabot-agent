package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/action"
	"github.com/AlonaBot/AlonaBot/sdk/adapter"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agent "github.com/AlonaBot/alonabot-agent"
)

type adapterFixtureParameters struct {
	Value string `json:"value"`
}

// TestAdapterToolDiscovery 验证模型按需加载后调用真实 Core 动作 RPC，重用历史并在撤权时停止调用。
func TestAdapterToolDiscovery(t *testing.T) {
	const name = "plugintest.echo_value"
	const modelName = "adapter__plugintest_echo_value__v1"
	const credential = "fixture-provider-key"
	var requests atomic.Int32
	var adapterCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		var loaded bool
		for _, tool := range request.Tools {
			loaded = loaded || tool.Function.Name == modelName
		}
		step := requests.Add(1)
		delta := map[string]any{"role": "assistant", "content": "ok"}
		finish := "stop"
		addCall := func(toolName, arguments string) {
			delete(delta, "content")
			delta["tool_calls"] = []any{map[string]any{"index": 0, "id": fmt.Sprintf("adapter-fixture-%d", step), "type": "function", "function": map[string]any{"name": toolName, "arguments": arguments}}}
			finish = "tool_calls"
		}
		switch step {
		case 1:
			if loaded {
				t.Error("adapter action must be deferred initially")
			}
			addCall("ToolSearch", `{"query":"echo_value"}`)
		case 2, 4:
			if !loaded {
				t.Errorf("adapter definition missing on request %d", step)
			}
			addCall(modelName, `{"value":"action result"}`)
		case 3, 5:
			var gotResult bool
			for _, message := range request.Messages {
				gotResult = gotResult || message.Content == `{"value":"action result"}`
			}
			if !gotResult {
				t.Error("actual adapter result was not returned to the model")
			}
		case 6:
			if loaded {
				t.Error("another target reloaded the previous target's action")
			}
		case 7:
			if loaded {
				t.Error("revoked action restored from history")
			}
			addCall(modelName, `{"value":"must not run"}`)
		case 8:
			if loaded {
				t.Error("revoked action reappeared after call")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", chunk, finish); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)

	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":%q}]}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL, credential)
	behavior := plugintest.Behavior{Action: func(_ context.Context, call plugintest.Call) (json.RawMessage, *errcode.Error) {
		adapterCalls.Add(1)
		if call.Name != name || call.Version != 1 {
			t.Errorf("unexpected adapter action %q version %d", call.Name, call.Version)
		}
		return call.Params, nil
	}}
	p := agent.New()
	definition, _ := action.Chat[adapterFixtureParameters, adapterFixtureParameters](adapter.Namespace(plugintest.AdapterID)).
		Name("echo_value").Description("Echo the fixture value").Effect(action.ReadOnly).Export()
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Operations(behavior).Action(definition).Start()
	chat, user := plugintest.Group("action-test"), plugintest.User{ID: "owner"}
	h.Text(chat, user, "/ask load an action").RequireReply(t, "ok")
	h.Text(chat, user, "/ask run it again").RequireReply(t, "ok")
	h.Text(plugintest.Group("other"), user, "/ask is the action loaded here").RequireReply(t, "ok")

	// 撤销后下一轮重新查询，不得沿用保留的旧动作或通过猜测模型工具名绕过策略。
	client := h.DebugClient()
	body := fmt.Sprintf(`{"plugin_id":"plugintest_adapter_plugintest","service":%q,"policy":"deny"}`, adapterops.ActionOperation(name, 1))
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, client.URL+"/api/v2/tools/policies", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = client.Host
	request.Header.Set("Authorization", "Bearer "+client.Token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("deny platform action status = %d", response.StatusCode)
	}
	h.Text(chat, user, "/ask do it once more").RequireReply(t, "ok")
	if got := adapterCalls.Load(); got != 2 {
		t.Fatalf("adapter calls=%d, want 2", got)
	}
}
