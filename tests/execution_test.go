package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestRetainedTurn 已完成的静默轮次允许重取结果，取消和订阅均维持原终态。
func TestRetainedTurn(t *testing.T) {
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		t.Error("silent turn reached chat model")
		w.WriteHeader(http.StatusBadRequest)
	})
	t.Cleanup(upstream.Close)
	startRetainedTurn(t, chatConfig(upstream.URL)).private("owner").say("/retained").RequireReply(t, "turn retained")
}

// TestScheduledReminderTime 验证模型收到 Core 的计划时间和 Agent 的实际执行时间。
func TestScheduledReminderTime(t *testing.T) {
	// TriggerTask 以 Core 测试时钟作为计划时间，Agent 仍使用主机时钟。
	started := time.Now().Truncate(time.Second)
	planned := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		input := request.Messages[len(request.Messages)-1].Content
		_, times, found := strings.Cut(input, " time=")
		actual, rest, _ := strings.Cut(times, " scheduled_at=")
		run, err := time.Parse(time.RFC3339, actual)
		if !found || err != nil || run.Before(started) || run.After(time.Now()) || !strings.HasPrefix(rest, planned.Local().Format(time.RFC3339)+"]\nremind me") {
			t.Errorf("scheduled input = %q", input)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(upstream.Close)

	h, trigger := startReminder(t, chatConfig(upstream.URL), planned)
	var created struct{ Key string }
	body := h.manage(http.MethodPost, pageAPI+"tasks", map[string]string{"prompt": "remind me", "sid": groupSID("scheduled"), "at": time.Now().Add(time.Hour).Format(time.RFC3339)})
	if err := json.Unmarshal(body, &created); err != nil || created.Key == "" {
		t.Fatalf("created task=%s error=%v", body, err)
	}
	reply := trigger(created.Key)
	reply.RequireReply(t, "done")
	key := h.conversationKey()
	if reply.Sends[0].To != groupSID("scheduled") || key != "task/"+created.Key {
		t.Fatalf("task %s delivered to %s, history=%s", created.Key, reply.Sends[0].To, key)
	}
}

// TestRedirectRecipient 验证改口保留正在生成的表格，并在旧收件人的发送调用开始前截住它。
func TestRedirectRecipient(t *testing.T) {
	// 1. 用真实工具调用界定改口时刻。
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	started, resume := make(chan struct{}, 1), make(chan struct{})
	var tables, mails, requests atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "office", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "table", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(c context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		tables.Add(1)
		started <- struct{}{}
		select {
		case <-resume:
		case <-c.Done():
			return nil, nil, c.Err()
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "table-ready"}}}, nil, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "mail"}, func(context.Context, *mcp.CallToolRequest, struct {
		To string `json:"to"`
	}) (*mcp.CallToolResult, any, error) {
		mails.Add(1)
		return &mcp.CallToolResult{}, nil, nil
	})
	tools := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	t.Cleanup(tools.Close)

	// 2. 同一响应规划两项操作，下一次请求必须保留两条对应的结果。
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"sheet","type":"function","function":{"name":"mcp__office__table","arguments":"{}"}},{"index":1,"id":"old-mail","type":"function","function":{"name":"mcp__office__mail","arguments":"{\"to\":\"张三\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		var body struct {
			Messages []struct {
				ID      string `json:"tool_call_id"`
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		results := map[string]string{}
		changes := 0
		for _, m := range body.Messages {
			results[m.ID] = string(m.Content)
			changes += strings.Count(string(m.Content), "改发给李四")
		}
		if changes != 1 || !strings.Contains(results["sheet"], "table-ready") || results["old-mail"] == "" || !strings.Contains(results["old-mail"], "operation was skipped") {
			t.Errorf("changes=%d sheet=%s mail=%s", changes, results["sheet"], results["old-mail"])
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	t.Cleanup(upstream.Close)

	// 3. 通过 Core 派发追补，等待回执后再允许工具返回。
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat","tool_search":false,"mcp_servers":[{"name":"office","transport":"streamable-http","url":%q}]}`, upstream.URL, tools.URL)
	chat := startAgent(t, config).private("alice")
	pending := chat.submit(message.Text("/ask 生成表格发给张三"))
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	out, err := chat.submit(message.Text("/steer 改发给李四"))(ctx)
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Sends) != 1 {
		t.Fatalf("steer: %+v", out)
	}
	result, err := pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	result.RequireReply(t, "done")
	if tables.Load() != 1 || mails.Load() != 0 {
		t.Fatalf("tables=%d mails=%d requests=%d", tables.Load(), mails.Load(), requests.Load())
	}
}

// TestInterruptedTurn 在上游仍等待时取消或重置，核对旧回复和下一轮实际使用的历史。
func TestInterruptedTurn(t *testing.T) {
	for _, action := range []string{"stop", "new", "page"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var requests atomic.Int32
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				switch requests.Add(1) {
				case 1:
					answer(w, "saved-reply")
				case 2:
					close(entered)
					select {
					case <-release:
						answer(w, "late-reply")
					case <-r.Context().Done():
					case <-ctx.Done():
					}
				default:
					body := string(raw)
					if strings.Contains(body, "saved-reply") != (action == "stop") || strings.Contains(body, "late-reply") || action != "stop" && strings.Contains(body, "old-question") {
						t.Errorf("%s left incorrect history: %s", action, body)
					}
					answer(w, "fresh")
				}
			})
			t.Cleanup(upstream.Close)
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			h := startAgent(t, chatConfig(upstream.URL))
			chat := h.private("owner")
			chat.say("/ask seed").RequireReply(t, "saved-reply")
			pending := chat.submit(message.Text("/ask old-question"))
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if action == "page" {
				h.clear(h.conversationKey())
			} else {
				control, err := chat.submit(message.Text("/" + action))(ctx)
				if err != nil {
					t.Fatal(err)
				}
				singleText(t, control)
			}
			unblock()
			result, err := pending(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, sent := range result.Sends {
				if strings.Contains(sent.Text(), "late-reply") {
					t.Fatalf("%s delivered old reply: %+v", action, sent)
				}
			}
			if action != "stop" {
				requireCleared(t, h)
			}
			chat.say("/ask fresh").RequireReply(t, "fresh")
		})
	}
}

type management interface {
	manage(method, path string, body any) []byte
}

// requireCleared 经 Core 目录确认清空已经持久化。
func requireCleared(t *testing.T, h management) {
	t.Helper()
	var rows []json.RawMessage
	raw := h.manage(http.MethodGet, conversations, nil)
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 0 {
		t.Fatalf("conversation survived reset: %s, %v", raw, err)
	}
}
