//go:build unix

package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentpkg "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/internal/modelservicecaller"
)

// TestAgentTurn 经真实 Core 与插件调用方验证轮次提交、自动投递与 BeforeRun 跳过。
func TestAgentTurn(t *testing.T) {
	// 1. 脚本化 Provider 返回一段文本，并记录实际请求次数。
	var mu sync.Mutex
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	p := agentpkg.New()
	caller := modelservicecaller.New()
	configuration, err := json.Marshal(map[string]any{
		"providers":  []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models":     []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024}},
		"chat_model": "chat", "tool_search": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 元数据 request=skip 的轮次由 BeforeRun 跳过，其余轮次正常执行。
	var outcomes []hook.RunOutcome
	modelservicecaller.RegisterTurnHooks(caller,
		func(c *sdk.AgentHookContext, in hook.RunInput) (hook.RunPatch, error) {
			return hook.RunPatch{Skip: in.Metadata["request"] == "skip"}, nil
		},
		func(c *sdk.AgentHookContext, out hook.RunOutcome) error {
			mu.Lock()
			defer mu.Unlock()
			outcomes = append(outcomes, out)
			return nil
		})

	// 3. 调用方从聊天续程提交轮次，等待结果并核对状态、候选输出与投递事实。
	caller.Command("turn").Args("text").Handle(func(c *sdk.CommandContext, decision string) (message.Content, error) {
		turn, err := modelservicecaller.RunTurn(c, agent.TurnRequest{
			Input:       message.Chain{message.Text("hello")},
			Instruction: "reply briefly",
			Metadata:    map[string]string{"request": decision},
		})
		if err != nil {
			return nil, err
		}
		if turn.ID() == "" {
			return nil, fmt.Errorf("turn id is empty")
		}
		result, err := turn.Result(c)
		if err != nil {
			return nil, err
		}
		if _, err := turn.Status(c); errcode.Of(err) != errcode.NotFound {
			return nil, fmt.Errorf("status after collecting result: got %v, want NotFound", err)
		}
		return message.Text(fmt.Sprintf("%s/%s/%d/%d", result.Status, result.Model, len(result.Deliveries), len(result.Run.Text))), nil
	})
	h := plugintest.New(t).
		Plugin(p).
		Plugin(caller).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	user := plugintest.User{ID: "owner"}

	// 4. 正常轮次完成自动投递，投递句柄与候选输出都保留。
	sent := h.Text(plugintest.Private(user.ID), user, "/turn reply").Sends
	if len(sent) != 2 || sent[0].Text() != "hello" || sent[1].Text() != "completed/chat/1/5" {
		t.Fatalf("turn delivery and command reply = %+v", sent)
	}

	// 5. 跳过轮次不调用模型也不写历史，状态为 silent。
	h.Text(plugintest.Private(user.ID), user, "/turn skip").RequireReply(t, "silent//0/0")
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("provider requests = %d, want 1", requests)
	}
	if len(outcomes) != 2 {
		t.Fatalf("run outcomes = %d, want 2", len(outcomes))
	}
	if !outcomes[0].HistoryWritten || outcomes[0].Skipped || outcomes[0].Failure != nil || len(outcomes[0].Deliveries) != 1 {
		t.Fatalf("first run outcome: %+v", outcomes[0])
	}
	if outcomes[1].HistoryWritten || !outcomes[1].Skipped || outcomes[1].Failure != nil || len(outcomes[1].Deliveries) != 0 {
		t.Fatalf("skipped run outcome: %+v", outcomes[1])
	}
}
