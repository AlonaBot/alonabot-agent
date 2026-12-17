package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	const retiredName = "adapter__plugintest_retired_value__v1"
	const credential = "fixture-provider-key"
	var requests atomic.Int32
	var adapterCalls atomic.Int32
	var inputBytes [2]atomic.Int64
	var searches [2]atomic.Int32
	var selected [2]atomic.Int32
	var validArguments atomic.Int32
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
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		var loaded, retired bool
		for _, tool := range request.Tools {
			loaded = loaded || tool.Function.Name == modelName
			retired = retired || tool.Function.Name == retiredName
		}
		step := requests.Add(1)
		turn := 0
		if step > 3 {
			turn = 1
		}
		if step <= 5 {
			inputBytes[turn].Add(int64(len(raw)))
		}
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
			searches[turn].Add(1)
			addCall("ToolSearch", fmt.Sprintf(`{"query":"select:%s,%s"}`, modelName, retiredName))
		case 2, 4:
			if !loaded {
				t.Errorf("adapter definition missing on request %d", step)
			}
			selected[turn].Add(1)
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
			if loaded || retired {
				t.Error("another target reloaded the previous target's action")
			}
		case 7:
			if !loaded || retired {
				t.Errorf("compaction must retain recent echo and remove uncalled older action: echo=%t retired=%t", loaded, retired)
			}
		case 8:
			if loaded {
				t.Error("revoked action restored from history")
			}
			addCall(modelName, `{"value":"must not run"}`)
		case 9:
			if loaded {
				t.Error("revoked action reappeared after call")
			}
		case 10:
			if loaded || retired {
				t.Error("new conversation recovered tools from cleared history")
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

	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":%q}]}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","max_output_tokens":1024,"context_window":32768}],"chat_model":"chat","compression_mode":"truncate"}`, upstream.URL, credential)
	behavior := plugintest.Behavior{Action: func(_ context.Context, call plugintest.Call) (json.RawMessage, *errcode.Error) {
		adapterCalls.Add(1)
		if call.Name != name || call.Version != 1 {
			t.Errorf("unexpected adapter action %q version %d", call.Name, call.Version)
		}
		var args adapterFixtureParameters
		if err := json.Unmarshal(call.Params, &args); err != nil || args.Value != "action result" {
			t.Errorf("unexpected adapter arguments %s: %v", call.Params, err)
		} else {
			validArguments.Add(1)
		}
		return call.Params, nil
	}}
	p := agent.New()
	definition, _ := action.Chat[adapterFixtureParameters, adapterFixtureParameters](adapter.Namespace(plugintest.AdapterID)).
		Name("echo_value").Description("Echo the fixture value").Effect(action.ReadOnly).Export()
	retiredDefinition, _ := action.Chat[adapterFixtureParameters, adapterFixtureParameters](adapter.Namespace(plugintest.AdapterID)).
		Name("retired_value").Description("Echo a different fixture value").Effect(action.ReadOnly).Export()
	h := plugintest.New(t).Plugin(p).Config(p, config).Admin("owner").AllowedInstances(p).Operations(behavior).
		Action(definition).Action(retiredDefinition).Start()
	chat, user := plugintest.Group("action-test"), plugintest.User{ID: "owner"}
	h.Text(chat, user, "/ask echo action result").RequireReply(t, "ok")
	h.Text(chat, user, "/ask echo action result").RequireReply(t, "ok")
	for i, stages := range []int{1, 0} {
		if got := searches[i].Load(); got != int32(stages) || selected[i].Load() != 1 || inputBytes[i].Load() == 0 {
			t.Fatalf("turn=%d searches=%d selected=%d input_bytes=%d", i+1, got, selected[i].Load(), inputBytes[i].Load())
		}
	}
	if got := validArguments.Load(); got != 2 {
		t.Fatalf("both fixture turns must submit valid action arguments, got %d", got)
	}
	t.Logf("fixture first/next: model requests=3/2 searches=%d/%d selected=%d/%d valid=1/1 input_json_bytes=%d/%d (not tokens)",
		searches[0].Load(), searches[1].Load(), selected[0].Load(), selected[1].Load(), inputBytes[0].Load(), inputBytes[1].Load())
	h.Text(plugintest.Group("other"), user, "/ask is the action loaded here").RequireReply(t, "ok")
	if result := h.Text(chat, user, "/compact"); len(result.Sends) != 1 || !strings.Contains(result.Sends[0].Text(), "Context processed") {
		t.Fatalf("manual compaction did not process the fixture: %+v", result)
	}
	h.Text(chat, user, "/ask which actions survived compaction").RequireReply(t, "ok")

	// 撤销后下一轮重新查询，不得沿用保留的旧动作或通过猜测模型工具名绕过策略。
	client := h.DebugClient()
	setPolicy := func(policy string) {
		t.Helper()
		body := fmt.Sprintf(`{"items":[{"plugin_id":"plugintest_adapter_plugintest","service":%q,"policy":%q}]}`, adapterops.ActionOperation(name, 1), policy)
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
			t.Fatalf("platform action policy %s status = %d", policy, response.StatusCode)
		}
	}
	setPolicy("deny")
	h.Text(chat, user, "/ask do it once more").RequireReply(t, "ok")
	setPolicy("inherit")
	h.Text(chat, user, "/new").RequireReply(t, "Conversation cleared.")
	h.Text(chat, user, "/ask echo action result").RequireReply(t, "ok")
	if got := adapterCalls.Load(); got != 2 {
		t.Fatalf("adapter calls=%d, want 2", got)
	}
}
