package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestMessageChanges 从模型可见的上一轮回执取句柄，经 Core 原地编辑后再撤回。
func TestMessageChanges(t *testing.T) {
	for _, policy := range []string{"default", "allow"} {
		t.Run(policy, func(t *testing.T) { testMessageChanges(t, policy == "allow") })
	}
}

func testMessageChanges(t *testing.T, allow bool) {
	updated := strings.Repeat("正文", 200) + "END"
	sid := message.SID(plugintest.InstanceID, message.ChatGroup, "changes", "")
	id := strings.Repeat("x", 1000)
	quoted := message.Ref(sid, id)
	chain := message.Chain{
		message.ReferenceSegment{Ref: quoted, Snapshot: &message.ForwardItem{Source: &message.ForwardSource{ExternalUserID: "bob", DisplayName: "Bob"}, Chain: message.Chain{message.Text("quoted")}}},
		message.Text("/ask edit then delete"),
	}
	var step atomic.Int32
	previous := regexp.MustCompile(`message_refs=\["([^"]+)"`)
	upstream := scriptedProvider(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := step.Add(1)
		last := request.Messages[len(request.Messages)-1]
		if (n == 3 || n == 4 && allow) && (last.Role != "tool" || !strings.Contains(last.Content, `"status":"accepted"`)) {
			t.Errorf("step %d receipt: %s", n, last.Content)
		}
		if n == 2 || n == 3 {
			var ref string
			for _, m := range request.Messages {
				if match := previous.FindStringSubmatch(m.Content); match != nil {
					ref = match[1]
					break
				}
			}
			if ref == "" {
				t.Error("missing previous delivery reference")
			}
			name, args := "EditMessage", fmt.Sprintf(`{"message_ref":%q,"text":%q}`, ref, updated)
			if n == 3 {
				encoded, err := json.Marshal([]string{ref, quoted})
				if err != nil {
					t.Error(err)
					return
				}
				name, args = "DeleteMessage", fmt.Sprintf(`{"message_refs":%s}`, encoded)
			}
			if _, err := fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", n, name, args); err != nil {
				t.Error(err)
			}
			return
		}
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
	p := agent.New()
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.edit", "message.delete", "message.buttons", "message.reference").Start()
	chat, user := plugintest.Group("changes"), plugintest.User{ID: "alice"}
	first := h.Text(chat, user, "/ask reply")
	first.RequireReply(t, "ok")
	if allow {
		manage(t, h, http.MethodPut, "/api/v1/tools/policies", map[string]string{"plugin_id": "alonabot-agent-official", "service": "agent/delete_message", "policy": "allow"})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	before := len(h.Calls())
	pending := h.Submit(chat, user, chain)
	if !allow {
		calls, err := h.WaitCalls(ctx, before+2)
		if err != nil {
			t.Fatal(err)
		}
		prompt := calls[before+1]
		if prompt.Operation != "message.send" || !strings.Contains(prompt.Chain.Text(), first.Sends[0].Result.Ref()) || !strings.Contains(prompt.Chain.Text(), "2") || !strings.Contains(prompt.Chain.Text(), "…") {
			t.Fatalf("expected batch confirmation, got %s %s", prompt.Operation, prompt.Chain.Text())
		}
		h.Click(user, plugintest.Sent{Chain: prompt.Chain, To: prompt.To, Result: prompt.SendResult}, "deny")
	}
	second, err := pending.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sends) == 0 || second.Sends[0].Edited != first.Sends[0].Result.Ref() || second.Sends[0].Text() != updated {
		t.Fatal("edit did not preserve full text and target")
	}
	var deleted []string
	for _, call := range second.Calls {
		if call.Operation == "message.delete" {
			deleted = append(deleted, call.MessageIDs...)
		}
	}
	ids := []string{first.Sends[0].Result.PrimaryPlatformMessageID, id}
	if allow && !slices.Equal(deleted, ids) || !allow && len(deleted) > 0 {
		t.Fatalf("allow=%t, deleted %d messages", allow, len(deleted))
	}
}
