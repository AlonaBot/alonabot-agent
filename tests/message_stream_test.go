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

func markdownModelConfig(t *testing.T, replies []string, split bool) string {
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
		reply := replies[step]
		if split {
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q}}]}`+"\n\n", reply[:2])
			reply = reply[2:]
		}
		_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", reply)
	}))
	t.Cleanup(upstream.Close)
	return fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
}

// TestStreamMarkdown 经 Core 检查原消息的实体编辑，以及编辑被拒后下一轮读到的原文。
func TestStreamMarkdown(t *testing.T) {
	// 1. 前两轮分别接受和拒绝编辑，第三轮返回纯文本。
	replies := []string{"**first**", "**second**", "plain"}
	p := agent.New()
	config := markdownModelConfig(t, replies, false)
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

// TestBufferedMarkdown 经 Core 检查无编辑能力时的首发格式和重发条件。
func TestBufferedMarkdown(t *testing.T) {
	replies := []string{"**first**", "plain", "**rejected**", "**unknown**"}
	p := agent.New()
	config := markdownModelConfig(t, replies, true)
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.markdown").Operations(plugintest.Behavior{Send: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		text := call.Chain[0].(message.TextSegment)
		failure := errcode.Unavailable.New("delivery failed")
		part := message.PartResult{SegmentIndexes: []uint32{0}, Error: failure}
		switch text.Text {
		case "rejected":
			part.Status = message.PartRejected
			return &message.SendResult{Session: call.To, Status: message.SendRejected, PartResults: []message.PartResult{part}}, failure
		case "unknown":
			part.Status = message.PartUnknown
			return &message.SendResult{Session: call.To, Status: message.SendUnknown, PartResults: []message.PartResult{part}}, failure
		}
		return call.SendResult, nil
	}}).Start()

	for _, reply := range replies {
		result := h.Text(plugintest.Private("alice"), plugintest.User{ID: "alice"}, "/ask next")
		sends := result.Sends
		// 结果未知时，原会话错误处理仍会单独通知用户。
		if reply == "**unknown**" && len(sends) == 2 && sends[1].Text() == "The agent could not complete this request. Please try again later." {
			sends = sends[:1]
		}
		want := 1
		if reply == "**rejected**" {
			want = 2
		}
		if len(sends) != want || sends[0].Op != "send" {
			t.Fatalf("%q sends = %+v, outcomes = %+v", reply, sends, result.Outcomes)
		}
		first := sends[0].Chain[0].(message.TextSegment)
		if reply == "plain" {
			if first.Text != reply || len(first.Entities) != 0 {
				t.Fatalf("plain reply = %+v", first)
			}
		} else if "**"+first.Text+"**" != reply || len(first.Entities) != 1 || first.Entities[0].Type != message.EntityBold {
			t.Fatalf("formatted reply = %+v", first)
		}
		if want == 2 && (sends[1].Text() != reply || sends[1].Result.Status != message.SendAccepted) {
			t.Fatalf("fallback = %+v", sends[1])
		}
	}
}
