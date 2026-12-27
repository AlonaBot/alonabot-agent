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
	"github.com/AlonaBot/AlonaBot/sdk/action"
	"github.com/AlonaBot/AlonaBot/sdk/adapter"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// TestMessageChanges 核对撤回的默认确认、显式放行、目录同步失败和恢复，编辑始终沿用原策略。
func TestMessageChanges(t *testing.T) {
	for _, mode := range []string{"default", "allow", "unpublished", "recovered"} {
		t.Run(mode, func(t *testing.T) { testMessageChanges(t, mode) })
	}
}

func testMessageChanges(t *testing.T, mode string) {
	allow := mode == "allow" || mode == "recovered"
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
			writeMessageCall(t, w, n, name, args)
			return
		}
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	config := messageChangeConfig(upstream.URL)
	// 仅给故障实例附加无效声明，让 SDK 拒绝整份目录。
	original := builtin.Operations
	if mode == "unpublished" || mode == "recovered" {
		builtin.Operations = append(slices.Clone(original), tool.OperationSpec{})
	}
	operations := builtin.Operations
	p := agent.New()
	builtin.Operations = original
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.edit", "message.delete", "message.buttons", "message.reference").Start()
	chat, user := plugintest.Group("changes"), plugintest.User{ID: "alice"}
	if mode == "recovered" {
		// 先完整经历一次同步失败，再触发新一轮发现，待 Core 识别操作后才可配置策略。
		h.Text(plugintest.Group("warmup"), user, "/ask warmup").RequireReply(t, "ok")
		operations[len(operations)-1].Name = "test/recovered"
		step.Store(0)
	}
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

func messageChangeConfig(url string) string {
	return fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, url)
}

func writeMessageCall(t *testing.T, w http.ResponseWriter, n int32, name, args string) {
	t.Helper()
	if _, err := fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", n, name, args); err != nil {
		t.Error(err)
	}
}

// TestDeleteFromGroupHistory 从无引用的群聊请求查历史，直接使用返回的句柄撤回指定消息。
func TestDeleteFromGroupHistory(t *testing.T) {
	const group = "9001"
	sid := message.SID(plugintest.InstanceID, message.ChatGroup, group, "")
	var step atomic.Int32
	upstream := scriptedProvider(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := request.Messages[len(request.Messages)-1]
		n := step.Add(1)
		switch n {
		case 1:
			writeMessageCall(t, w, n, "ToolSearch", `{"query":"select:adapter__onebot11_get_group_msg_history"}`)
			return
		case 2:
			writeMessageCall(t, w, n, "adapter__onebot11_get_group_msg_history", `{}`)
			return
		case 3:
			var page struct {
				Messages []struct {
					Ref string `json:"message_ref"`
				}
			}
			if err := json.Unmarshal([]byte(last.Content), &page); err != nil || len(page.Messages) != 1 || page.Messages[0].Ref != message.Ref(sid, "201") {
				t.Errorf("group history missing current session reference: %s", last.Content)
				break
			}
			writeMessageCall(t, w, n, "DeleteMessage", fmt.Sprintf(`{"message_refs":[%q]}`, page.Messages[0].Ref))
			return
		case 4:
			if last.Role != "tool" || !strings.Contains(last.Content, `"status":"accepted"`) {
				t.Errorf("delete receipt: %s", last.Content)
			}
		}
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	history := action.Chat[struct{}, map[string]any](adapter.Namespace("onebot11")).Name("get_group_msg_history").Description("读取当前群历史").Effect(action.ReadOnly)
	p := agent.New()
	h := plugintest.New(t).Plugin(p).Config(p, messageChangeConfig(upstream.URL)).AllowedInstances(p, plugintest.InstanceID).Adapter("onebot11").Capabilities("message.send", "message.delete").Action(history).Operations(plugintest.Behavior{Action: func(_ context.Context, c plugintest.Call) (json.RawMessage, *errcode.Error) {
		if c.Name != "onebot11.get_group_msg_history" || c.To != sid {
			t.Errorf("unexpected history target: %s %s", c.Name, c.To)
		}
		return json.RawMessage(`{"messages":[{"group_id":9001,"message_id":201,"message_type":"group","raw_message":"发错了"}]}`), nil
	}}).Start()
	manage(t, h, http.MethodPut, "/api/v1/tools/policies", map[string]string{"plugin_id": "alonabot-agent-official", "service": "agent/delete_message", "policy": "allow"})
	result := h.Text(plugintest.Group(group), plugintest.User{ID: "22"}, "/ask 撤回刚才那条发错了的消息")
	result.RequireReply(t, "ok")
	if len(result.Calls) != 3 || result.Calls[1].Operation != "message.delete" || result.Calls[1].To != sid || !slices.Equal(result.Calls[1].MessageIDs, []string{"201"}) {
		t.Fatalf("unexpected calls: %+v", result.Calls)
	}
}

// TestEmptyReplyAfterEdit 仅确认原消息编辑成功时允许模型空正文结束，且仍须把回执交回模型。
func TestEmptyReplyAfterEdit(t *testing.T) {
	for _, mode := range []string{"accepted", "rejected", "no-edit"} {
		t.Run(mode, func(t *testing.T) {
			ref := message.Ref(message.SID(plugintest.InstanceID, message.ChatGroup, "changes", ""), "301")
			var step atomic.Int32
			upstream := scriptedProvider(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if step.Add(1) == 1 && mode != "no-edit" {
					writeMessageCall(t, w, 1, "EditMessage", fmt.Sprintf(`{"message_ref":%q,"text":"updated"}`, ref))
					return
				}
				if mode != "no-edit" {
					var request struct {
						Messages []struct{ Role, Content string }
					}
					if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					last := request.Messages[len(request.Messages)-1]
					if last.Role != "tool" || !strings.Contains(last.Content, `"status":"`+mode+`"`) {
						t.Errorf("edit receipt: %s", last.Content)
					}
				}
				if _, err := fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n"); err != nil {
					t.Error(err)
				}
			})
			defer upstream.Close()
			p := agent.New()
			h := plugintest.New(t).Plugin(p).Config(p, messageChangeConfig(upstream.URL)).AllowedInstances(p).Capabilities("message.send", "message.edit", "message.reference").Operations(plugintest.Behavior{Edit: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
				if mode == "rejected" {
					return &message.SendResult{Status: message.SendRejected}, errcode.PermissionDenied.New("edit denied")
				}
				return call.SendResult, nil
			}}).Start()
			result := h.Submit(plugintest.Group("changes"), plugintest.User{ID: "alice"}, message.Chain{
				message.ReferenceSegment{Ref: ref, Snapshot: &message.ForwardItem{Source: &message.ForwardSource{ExternalUserID: plugintest.AccountID}, Chain: message.Chain{message.Text("old")}}},
				message.Text("/ask 只编辑，别另发"),
			})
			out, err := result.Wait(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if mode != "no-edit" && step.Load() != 2 {
				t.Fatalf("model calls = %d", step.Load())
			}
			if mode == "accepted" {
				if len(out.Sends) != 1 || out.Sends[0].Edited != ref || out.Sends[0].Text() != "updated" {
					t.Fatalf("unexpected sends: %+v", out.Sends)
				}
				return
			}
			if mode == "rejected" {
				if len(out.Sends) != 2 || out.Sends[0].Err == nil || out.Sends[1].Op != "send" || !strings.HasPrefix(out.Sends[1].Text(), "The model returned no reply.") {
					t.Fatalf("expected failed edit and empty reply notice: %+v", out.Sends)
				}
				return
			}
			out.RequireReply(t, "The model returned no reply.")
		})
	}
}

// TestEditHistory 跨轮检查原消息的最新正文，失败的编辑不得覆盖已确认的版本。
func TestEditHistory(t *testing.T) {
	updated := strings.Repeat("完整正文", 150) + "END"
	var step atomic.Int32
	var original atomic.Value
	upstream := scriptedProvider(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		text := ""
		n := step.Add(1)
		switch n {
		case 1:
			text = "original-body"
		case 2:
			writeMessageCall(t, w, n, "EditMessage", fmt.Sprintf(`{"message_ref":%q,"text":%q}`, original.Load(), updated))
			return
		case 4, 6:
			ref := original.Load().(string)
			var edits int
			for _, m := range request.Messages {
				if strings.Contains(m.Content, "original-body") || strings.Contains(m.Content, "unconfirmed-body") || strings.Contains(m.Content, `[Message delivery] message_refs=["`+ref+`"]`) {
					t.Errorf("stale or unconfirmed delivery: %s", m.Content)
				}
				if strings.Contains(m.Content, `[Edited] message_refs=["`+ref+`"]`+"\n"+updated) && m.Role == "user" {
					edits++
				}
			}
			if edits != 1 {
				t.Errorf("step %d: found %d complete edits for %q", n, edits, ref)
			}
			if n == 4 {
				writeMessageCall(t, w, n, "EditMessage", fmt.Sprintf(`{"message_ref":%q,"text":"unconfirmed-body"}`, ref))
				return
			}
			text = "verified"
		case 5:
			text = "rejected"
		}
		if _, err := fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", text); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	p := agent.New()
	h := plugintest.New(t).Plugin(p).Config(p, messageChangeConfig(upstream.URL)).AllowedInstances(p).Capabilities("message.send", "message.edit").Operations(plugintest.Behavior{Edit: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		if call.Chain.Text() == "unconfirmed-body" {
			return &message.SendResult{Status: message.SendRejected}, errcode.PermissionDenied.New("edit denied")
		}
		return call.SendResult, nil
	}}).Start()
	chat, user := plugintest.Group("changes"), plugintest.User{ID: "alice"}
	first := h.Text(chat, user, "/ask send")
	first.RequireReply(t, "original-body")
	original.Store(first.Sends[0].Result.Ref())
	second := h.Text(chat, user, "/ask edit")
	if len(second.Sends) != 1 || second.Sends[0].Edited != first.Sends[0].Result.Ref() || second.Sends[0].Text() != updated {
		t.Fatalf("unexpected edit: %+v", second.Sends)
	}
	third := h.Text(chat, user, "/ask edit again")
	if len(third.Sends) != 2 || third.Sends[0].Err == nil {
		t.Fatalf("expected rejected edit: %+v", third.Sends)
	}
	h.Text(chat, user, "/ask check").RequireReply(t, "verified")
}
