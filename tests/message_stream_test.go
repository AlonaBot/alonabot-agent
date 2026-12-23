package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestStreamMarkdown 经 Core 检查原消息的实体编辑，以及编辑被拒后下一轮读到的原文。
func TestStreamMarkdown(t *testing.T) {
	// 1. 前两轮分别接受和拒绝编辑，第三轮返回纯文本。
	replies := []string{"**first**", "**second**", "plain"}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		step := 0
		for _, m := range request.Messages {
			if m.Role == "assistant" {
				if step >= len(replies)-1 || string(m.Content) != fmt.Sprintf("%q", replies[step]) {
					t.Errorf("unexpected history at %d: %s", step, m.Content)
					return
				}
				step++
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", replies[step])
	}))
	defer upstream.Close()
	p := agent.New()
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.edit", "message.markdown").Operations(plugintest.Behavior{Edit: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		if call.Chain[0].(message.TextSegment).Text == "second" {
			return nil, errcode.Unavailable.New("edit failed")
		}
		return call.SendResult, nil
	}}).Start()

	// 2. 每轮只首发一次，格式编辑使用同一条消息的句柄。
	for i, reply := range replies {
		result := h.Text(plugintest.Private("alice"), plugintest.User{ID: "alice"}, "/ask next")
		for _, outcome := range result.Outcomes {
			if outcome.Err != nil {
				t.Fatal(outcome.Err)
			}
		}
		sends := result.Sends
		if len(sends) == 0 || sends[0].Op != "send" || sends[0].Text() != reply {
			t.Fatalf("round %d sends = %+v", i, sends)
		}
		if reply == "plain" {
			if len(sends) != 1 {
				t.Fatalf("plain reply edited: %+v", sends)
			}
			continue
		}
		if len(sends) != 2 || sends[1].Op != "edit" || sends[1].Edited != sends[0].Result.Ref() || (sends[1].Err != nil) != (i == 1) {
			t.Fatalf("round %d edit = %+v", i, sends)
		}
		text := sends[1].Chain[0].(message.TextSegment)
		if "**"+text.Text+"**" != reply || len(text.Entities) != 1 || text.Entities[0].Type != message.EntityBold {
			t.Fatalf("formatted text = %+v", text)
		}
	}
}
