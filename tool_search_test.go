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

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestToolSearch 经真实 Core、Agent 和 MCP 验证搜索加载、执行回传及新轮次重置。
func TestToolSearch(t *testing.T) {
	// 1. MCP 提供一个可真实调用的工具，Core 工具复用 Agent 已注册的记忆服务。
	var mcpCalls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "search-test", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "MCP search echo", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(_ context.Context, _ *mcp.CallToolRequest, input struct {
		Text string `json:"text"`
	}) (*mcp.CallToolResult, any, error) {
		mcpCalls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: input.Text}}}, nil, nil
	})
	mcpHTTP := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	t.Cleanup(mcpHTTP.Close)

	// 2. Provider 检查每次实际请求，并依次搜索、调用命中的两种工具和读取新轮次。
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Tools []struct {
				Function struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Parameters  json.RawMessage `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role       string `json:"role"`
				Content    string `json:"content"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		step := requests.Add(1)
		definitions := make(map[string]json.RawMessage)
		for _, tool := range request.Tools {
			definitions[tool.Function.Name] = tool.Function.Parameters
			if (step == 1 || step == 4) && (tool.Function.Description == "MCP search echo" || strings.HasPrefix(tool.Function.Description, "Update chat notes")) {
				t.Errorf("external tool leaked into initial request: %s", tool.Function.Name)
			}
		}
		if _, ok := definitions["search_tools"]; !ok {
			t.Error("default tool search is missing")
		}
		call := func(index int, id, name, arguments string) map[string]any {
			return map[string]any{"index": index, "id": id, "type": "function", "function": map[string]string{"name": name, "arguments": arguments}}
		}
		delta := map[string]any{"content": "done"}
		finish := "stop"
		switch step {
		case 1:
			delta = map[string]any{"tool_calls": []any{call(0, "search-1", "search_tools", `{"query":"notes echo"}`)}}
			finish = "tool_calls"
		case 2:
			var found struct {
				Tools []struct {
					Name         string `json:"name"`
					OriginalName string `json:"original_name"`
					Description  string `json:"description"`
				} `json:"tools"`
			}
			for _, message := range request.Messages {
				if message.ToolCallID == "search-1" {
					if err := json.Unmarshal([]byte(message.Content), &found); err != nil {
						t.Error(err)
					}
				}
			}
			if len(found.Tools) != 2 {
				t.Errorf("search tools = %+v, want Core memory and MCP echo", found.Tools)
			}
			var calls []any
			for index, tool := range found.Tools {
				if len(definitions[tool.Name]) == 0 || tool.Description == "" {
					t.Errorf("loaded definition or description missing: %+v", tool)
				}
				switch tool.OriginalName {
				case "alonabot-agent-official/memory":
					calls = append(calls, call(index, "memory-1", tool.Name, `{"operations":[{"op":"add","target":"user","text":"remembered via search"}]}`))
				case "mcp/echo/echo":
					calls = append(calls, call(index, "echo-1", tool.Name, `{"text":"echo via search"}`))
				default:
					t.Errorf("unexpected search match: %+v", tool)
				}
			}
			delta = map[string]any{"tool_calls": calls}
			finish = "tool_calls"
		case 3:
			results := make(map[string]string)
			for _, message := range request.Messages {
				if message.Role == "tool" {
					results[message.ToolCallID] = message.Content
				}
			}
			if results["memory-1"] != "{}" || !strings.Contains(results["echo-1"], "echo via search") {
				t.Errorf("tool execution results = %+v", results)
			}
			if len(definitions) != 8 {
				t.Errorf("loaded tools = %d, want 6 builtins and 2 matches", len(definitions))
			}
		case 4:
			messages, _ := json.Marshal(request.Messages)
			if !strings.Contains(string(messages), "remembered via search") {
				t.Error("Core memory invocation did not persist the note")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
		end, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}})
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk, end); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)
	p := agent.New()
	configuration, _ := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_key": "test"}}},
		"models":    []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_tokens": 1024}}, "chat_model": "chat",
	})
	h := plugintest.Start(t, plugintest.Plugin(p), plugintest.Config(p, string(configuration)), plugintest.AllowedInstances(p))
	dc := h.DebugClient()
	addBody, _ := json.Marshal(map[string]any{"name": "echo", "transport": "streamable-http", "url": mcpHTTP.URL})
	req, err := http.NewRequest(http.MethodPost, dc.URL+"/plugins/alonabot-agent-official/pages/api/mcp", strings.NewReader(string(addBody)))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = dc.Host
	req.Header.Set("Authorization", "Bearer "+dc.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /pages/api/mcp status = %d, want 201", resp.StatusCode)
	}
	chat, user := plugintest.Group("search"), plugintest.User{ID: "reader"}
	h.Text(chat, user, "/ask use the tools").RequireReply(t, "done")
	h.Text(chat, user, "/ask next turn").RequireReply(t, "done")
	if requests.Load() != 4 || mcpCalls.Load() != 1 {
		t.Fatalf("requests = %d, MCP calls = %d", requests.Load(), mcpCalls.Load())
	}
}
