package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestFreeConversationDispatch 经真实 Core、Agent 与 Provider 验证接纳后的独占、错误反馈和缺模型时的继续传播。
func TestFreeConversationDispatch(t *testing.T) {
	for _, configured := range []bool{true, false} {
		t.Run(fmt.Sprintf("configured=%v", configured), func(t *testing.T) {
			var fail atomic.Bool
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				if fail.Load() {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"invalid model"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"id\":\"reply\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"agent reply\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"reply\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(upstream.Close)
			p := agent.New()
			p.Raw().Priority(-100).Handle(func(c *sdk.CommandContext) error { return c.Reply("raw") })
			p.On(sdk.MessageCreated).ID("after-agent").Priority(10).
				Handle(func(c *sdk.EventContext) error { return c.Reply("observer") })
			configuration := map[string]any{"triggers": []string{"mention", "private", "wake_word"}, "wake_words": []string{"wake"}}
			if configured {
				configuration["providers"] = []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_key": "test"}}}
				configuration["models"] = []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_tokens": 128}}
				configuration["chat_model"] = "chat"
				configuration["max_attempts"] = 1
			}
			raw, err := json.Marshal(configuration)
			if err != nil {
				t.Fatal(err)
			}
			h := plugintest.Start(t, plugintest.Plugin(p), plugintest.Config(p, string(raw)), plugintest.AllowedInstances(p))
			member := plugintest.User{ID: "member"}
			for _, tc := range []struct {
				name    string
				chat    plugintest.Chat
				content message.Chain
				failure bool
				trigger bool
			}{
				{"mention", plugintest.Group("mention"), message.Chain{message.MentionSegment{ExternalUserID: plugintest.AccountID}, message.Text("hello")}, false, true},
				{"private", plugintest.Private(member.ID), message.Chain{message.Text("hello")}, false, true},
				{"wake", plugintest.Group("wake"), message.Chain{message.Text("wake hello")}, false, true},
				{"ordinary", plugintest.Group("ordinary"), message.Chain{message.Text("hello")}, false, false},
				{"provider failure", plugintest.Private("failure"), message.Chain{message.Text("hello")}, true, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					fail.Store(tc.failure)
					before := requests.Load()
					result := h.Message(tc.chat, member, tc.content)
					var replies []string
					for _, sent := range result.Sends {
						replies = append(replies, sent.Text())
					}
					if configured && tc.trigger {
						if len(replies) != 1 || slices.Contains(replies, "raw") || slices.Contains(replies, "observer") || requests.Load() != before+1 {
							t.Fatalf("accepted conversation: replies=%q requests=%d", replies, requests.Load()-before)
						}
						if !tc.failure && replies[0] != "agent reply" {
							t.Fatalf("reply = %q", replies[0])
						}
					} else {
						slices.Sort(replies)
						if !slices.Equal(replies, []string{"observer", "raw"}) || requests.Load() != before {
							t.Fatalf("unclaimed conversation: replies=%q requests=%d", replies, requests.Load()-before)
						}
					}
					failed := false
					for _, outcome := range result.Outcomes {
						if outcome.Err != nil {
							failed = true
							if !configured || !tc.failure {
								t.Fatalf("handler: %v", outcome.Err)
							}
						}
					}
					if configured && tc.failure && !failed {
						t.Fatal("provider failure was not returned")
					}
				})
			}
		})
	}
}
