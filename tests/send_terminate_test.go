package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestSendMessageTermination 通过脚本模型核对整批续调、平台回执、预发正文和下一轮历史。
func TestSendMessageTermination(t *testing.T) {
	const send = `{"parts":[{"type":"image","source":{"https_url":"https://example.com/a.png"},"caption":"chart"},{"type":"text","text":"note"}],"terminate":true}`
	for _, tc := range []struct {
		name, body, second, status string
		requests, sends            int
	}{
		{"steer", "", "", "accepted", 2, 2},
		{"complete", "", "", "accepted", 1, 1},
		{"streamed body", "before", "", "accepted", 1, 2},
		{"two complete sends", "", send, "accepted", 1, 2},
		{"progress", "", strings.Replace(send, "true", "false", 1), "accepted", 2, 3},
		{"query", "", `{"type":"image"}`, "accepted", 2, 2},
		{"rejected", "", "", "rejected", 2, 2},
		{"partial", "", "", "partial", 2, 2},
		{"unknown", "", "", "unknown", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 两次同内容发送也须逐项执行。续调时核对模型实际收到的 JSON。
			var requests atomic.Int32
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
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
				step := int(requests.Add(1))
				w.Header().Set("Content-Type", "text/event-stream")
				if step == 1 {
					var calls []any
					for i, args := range []string{send, tc.second} {
						if args == "" {
							continue
						}
						name := "SendMessage"
						if i == 1 && tc.name == "query" {
							name = "GetMessageFormat"
						}
						calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("call%d", i), "type": "function", "function": map[string]string{"name": name, "arguments": args}})
					}
					delta, _ := json.Marshal(map[string]any{"content": tc.body, "tool_calls": calls})
					_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", delta)
					return
				}
				if step <= tc.requests {
					if tc.name == "steer" {
						raw, _ := json.Marshal(request.Messages)
						if !strings.Contains(string(raw), "new question") {
							t.Error("missing steer")
						}
					}
					var receipts []string
					for _, m := range request.Messages {
						if m.Role == "tool" {
							var text string
							if err := json.Unmarshal(m.Content, &text); err != nil {
								t.Error(err)
							}
							receipts = append(receipts, text)
						}
					}
					if len(receipts) == 0 || !json.Valid([]byte(receipts[0])) || !strings.Contains(receipts[0], `"status":"`+tc.status+`"`) {
						t.Errorf("receipts = %v", receipts)
					}
					if len(receipts) > 0 && strings.Contains(receipts[0], "resend_safe") != (tc.status == "rejected" || tc.status == "partial") {
						t.Errorf("resend safety = %v", receipts)
					}
				} else if tc.requests == 1 {
					expected := 1
					if tc.second != "" {
						expected++
					}
					replay, _ := json.Marshal(request.Messages)
					if strings.Count(string(replay), "[image] chart") != expected || !strings.Contains(string(replay), tc.body) {
						t.Errorf("missing delivery in replay: %s", replay)
					}
				}
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"next\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			})
			defer upstream.Close()

			// 2. 模拟平台只对富消息注入投递失败，保留每段索引。
			p := agent.New()
			config := fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
			started, resume := make(chan struct{}), make(chan struct{})
			h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.edit").Operations(plugintest.Behavior{Send: func(ctx context.Context, c plugintest.Call) (*message.SendResult, *errcode.Error) {
				if _, ok := c.Chain[0].(message.ImageSegment); !ok {
					return c.SendResult, nil
				}
				if tc.name == "steer" {
					close(started)
					select {
					case <-resume:
					case <-ctx.Done():
						return nil, errcode.Cancelled.New("cancelled")
					}
				}
				if tc.status == "accepted" {
					return c.SendResult, nil
				}
				failure := errcode.Unavailable.New("delivery failed")
				result := &message.SendResult{Session: c.To, Status: message.SendRejected, PartResults: []message.PartResult{{SegmentIndexes: []uint32{0, 1}, Status: message.PartRejected, Error: failure}}}
				switch tc.status {
				case "unknown":
					result.Status = message.SendUnknown
					result.PartResults[0].Status = message.PartUnknown
				case "partial":
					result = c.SendResult
					result.Status = message.SendPartial
					result.PartResults[0].SegmentIndexes = []uint32{0}
					result.PartResults = append(result.PartResults, message.PartResult{PartIndex: 1, SegmentIndexes: []uint32{1}, Status: message.PartRejected, Error: failure})
				}
				return result, failure
			}}).Start()
			chat, user := plugintest.Group("room"), plugintest.User{ID: "alice"}
			pending := h.Submit(chat, user, message.Text("/ask chart"))
			if tc.name == "steer" {
				select {
				case <-started:
				case <-t.Context().Done():
					t.Fatal(t.Context().Err())
				}
				_, err := h.Submit(chat, user, message.Text("/steer new question")).Wait(t.Context())
				close(resume)
				if err != nil {
					t.Fatal(err)
				}
			}
			out, err := pending.Wait(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Sends) != tc.sends || int(requests.Load()) != tc.requests || tc.body != "" && out.Sends[0].Text() != tc.body {
				t.Fatalf("requests=%d sends=%+v", requests.Load(), out.Sends)
			}
			h.Text(chat, user, "/ask follow up").RequireReply(t, "next")
		})
	}
}
