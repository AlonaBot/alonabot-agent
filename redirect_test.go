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
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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
	defer tools.Close()

	// 2. 同一响应规划两项操作，下一次请求必须保留两条对应的结果。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		if changes != 1 || !strings.Contains(results["sheet"], "table-ready") || !strings.Contains(results["old-mail"], "用户补充了要求，该操作未执行") {
			t.Errorf("changes=%d sheet=%s mail=%s", changes, results["sheet"], results["old-mail"])
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	// 3. 通过 Core 派发追补，等待回执后再允许工具返回。
	p := agent.New()
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"s","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"s","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat","tool_search":false,"mcp_servers":[{"name":"office","transport":"streamable-http","url":%q}]}`, upstream.URL, tools.URL)
	h := plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Start()
	chat, user := plugintest.Private("alice"), plugintest.User{ID: "alice"}
	pending := h.Submit(chat, user, message.Text("/ask 生成表格发给张三"))
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	out, err := h.Submit(chat, user, message.Text("/steer 改发给李四")).Wait(ctx)
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Sends) != 1 {
		t.Fatalf("steer: %+v", out)
	}
	result, err := pending.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	result.RequireReply(t, "done")
	if tables.Load() != 1 || mails.Load() != 0 || requests.Load() != 2 {
		t.Fatalf("tables=%d mails=%d requests=%d", tables.Load(), mails.Load(), requests.Load())
	}
}
