package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestToolSearch 经真实 Core、MCP 和会话存储验证常驻工具、三种搜索方式、分段与历史。
func TestToolSearch(t *testing.T) {
	for _, search := range []bool{true, false} {
		t.Run(fmt.Sprintf("search_%t", search), func(t *testing.T) {
			// 1. 提供真实外部工具和技能，Schema 标记帮助识别延迟定义的意外泄露。
			var mcpCalls atomic.Int32
			server := mcp.NewServer(&mcp.Implementation{Name: "search-test", Version: "1.0.0"}, nil)
			mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Echo text from an external tool.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(_ context.Context, _ *mcp.CallToolRequest, input struct {
				Text string `json:"external_schema_marker"`
			}) (*mcp.CallToolResult, any, error) {
				mcpCalls.Add(1)
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: input.Text}}}, nil, nil
			})
			mcp.AddTool(server, &mcp.Tool{Name: "weather", Description: "查询实时天气 forecast", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{}, nil, nil
			})
			mcpHTTP := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
			t.Cleanup(mcpHTTP.Close)
			skillDir := t.TempDir()
			if err := os.Mkdir(filepath.Join(skillDir, "example"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(skillDir, "example", "SKILL.md"), []byte("---\nname: example\ndescription: Read the example skill.\n---\nExample instructions."), 0600); err != nil {
				t.Fatal(err)
			}
			const external = "plugin__model_service_caller__inspect"
			const echo = "mcp__echo__echo"
			const weather = "mcp__echo__weather"
			const secret = "integration-provider-credential"
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tools []struct {
						Function struct {
							Name       string          `json:"name"`
							Parameters json.RawMessage `json:"parameters"`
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
				definitions := map[string]json.RawMessage{}
				for _, tool := range request.Tools {
					definitions[tool.Function.Name] = tool.Function.Parameters
				}
				if step == 1 {
					last := len(request.Messages) - 1
					if last < 0 || request.Messages[last].Role != "user" || !strings.Contains(request.Messages[last].Content, "use the tools\n\n"+`Reply to the current speaker "小林" (speaker_id="owner")`) {
						t.Error("missing group speaker context after input")
					}
				}
				var system strings.Builder
				for _, entry := range request.Messages {
					if entry.Role == "system" {
						system.WriteString(entry.Content)
					}
				}
				for _, name := range []string{"Shell", "Memory", "SendMessage", "GetMessageFormat", "Skill", "ScheduleTask", "ListTasks", "CancelTask"} {
					if _, ok := definitions[name]; !ok {
						t.Errorf("builtin %s is missing at step %d", name, step)
					}
				}
				if search {
					if _, ok := definitions["ToolSearch"]; !ok {
						t.Error("ToolSearch is missing")
					}
					if step == 1 && (!strings.Contains(system.String(), "<available-deferred-tools>") || !strings.Contains(system.String(), echo) || !strings.Contains(system.String(), external)) {
						t.Errorf("deferred directory = %s", system.String())
					}
					if strings.Contains(system.String(), "external_schema_marker") {
						t.Error("deferred schema leaked into the system prompt")
					}
					if definitions["CallDeferred"] == nil {
						t.Error("CallDeferred is missing")
					}
					for _, name := range []string{echo, weather, external} {
						if definitions[name] != nil {
							t.Errorf("deferred tool %s leaked into the provider list", name)
						}
					}
				} else {
					if definitions["ToolSearch"] != nil || strings.Contains(system.String(), "<available-deferred-tools>") {
						t.Error("search disabled but search metadata was injected")
					}
					for _, name := range []string{echo, weather, external} {
						if definitions[name] == nil {
							t.Errorf("external definition %s is missing", name)
						}
					}
				}
				for _, rule := range []string{"actual newline", "sent automatically to the current chat", "SendMessage only for rich messages", "latest speaker_id", "only to the person who made it", "applies to everyone"} {
					if !strings.Contains(system.String(), rule) {
						t.Errorf("runtime rule %q missing", rule)
					}
				}
				call := func(index int, id, name, args string) map[string]any {
					return map[string]any{"index": index, "id": id, "type": "function", "function": map[string]string{"name": name, "arguments": args}}
				}
				delta := map[string]any{"content": "done"}
				finish := "stop"
				if search {
					var calls []any
					var restored strings.Builder
					loaded := map[string]json.RawMessage{}
					for _, m := range request.Messages {
						if m.Role == "user" {
							restored.WriteString(m.Content)
						}
						if m.Role == "tool" && step <= 7 {
							var page struct {
								Tools []struct {
									Name   string
									Schema json.RawMessage `json:"input_schema"`
								}
							}
							if err := json.Unmarshal([]byte(m.Content), &page); err != nil {
								t.Error(err)
							}
							for _, d := range page.Tools {
								loaded[d.Name] = d.Schema
							}
						}
					}
					switch step {
					case 1:
						delta["content"] = "before"
						calls = []any{call(0, "select", "ToolSearch", `{"query":"select:mcp__echo__echo"}`)}
					case 2:
						if !strings.Contains(string(loaded[echo]), "external_schema_marker") {
							t.Error("exact readable selection did not load echo")
						}
						delta["content"] = "between"
						calls = []any{call(0, "chinese", "ToolSearch", `{"query":"+查询天气 +"}`)}
					case 3:
						if loaded[weather] == nil {
							t.Error("Chinese fragment query did not load weather")
						}
						calls = []any{call(0, "english", "ToolSearch", `{"query":"+weather forecast"}`)}
					case 4:
						calls = []any{call(0, "browse", "ToolSearch", `{"query":"*","max_results":1}`)}
					case 5:
						var page struct {
							Tools []json.RawMessage `json:"tools"`
							Next  string            `json:"next_cursor"`
						}
						for _, entry := range request.Messages {
							if entry.ToolCallID == "browse" {
								if err := json.Unmarshal([]byte(entry.Content), &page); err != nil {
									t.Error(err)
								}
							}
						}
						if len(page.Tools) != 1 || page.Next != "1" {
							t.Errorf("browse page = %+v", page)
						}
						calls = []any{call(0, "next", "ToolSearch", `{"query":"*","cursor":"1","max_results":1}`)}
					case 6:
						calls = []any{call(0, "original", "ToolSearch", `{"query":"select:model-service-caller/inspect,mcp/echo/echo"}`)}
					case 7:
						if loaded[external] == nil || loaded[echo] == nil || loaded[weather] == nil {
							t.Error("definitions did not remain loaded")
						}
						delta["content"] = "running"
						calls = []any{call(0, "remember", "Memory", `{"operations":[{"op":"add","target":"user","text":"remembered through Core"},{"op":"add","target":"memory","text":"weekly meeting"}]}`), call(1, "echo", "CallDeferred", `{"name":"mcp__echo__echo","arguments":"{\"external_schema_marker\":\"`+secret+`\"}"}`), call(2, "failure", external, `{}`)}
					case 8:
						if strings.Contains(restored.String(), "[Saved notes of this chat") || strings.Contains(restored.String(), "[Saved profile of the current speaker") {
							t.Error("memory changed during the tool loop")
						}
					case 9:
						textView := restored.String()
						inputAt := strings.Index(textView, "next turn")
						notesAt := strings.Index(textView, "[Saved notes of this chat")
						profileAt := strings.Index(textView, "[Saved profile of the current speaker")
						if inputAt < 0 || notesAt <= inputAt || profileAt <= notesAt || !strings.Contains(textView[notesAt:profileAt], "weekly meeting") || !strings.Contains(textView[profileAt:], "remembered through Core") {
							t.Errorf("turn memory = %s", textView)
						}
						for _, name := range []string{echo, weather, external} {
							if !strings.Contains(restored.String(), name+": ") {
								t.Errorf("retained tool %s was not restored", name)
							}
						}
						raw, _ := json.Marshal(request.Messages)
						text := string(raw)
						for _, fragment := range []string{"remembered through Core", "[Tool mcp__echo__echo", "[Tool " + external, "fixture inspection failed", "error,"} {
							if !strings.Contains(text, fragment) {
								t.Errorf("history is missing %q: %s", fragment, text)
							}
						}
						if strings.Contains(text, secret) {
							t.Error("history leaked the provider credential")
						}
					}
					if len(calls) > 0 {
						delta["tool_calls"] = calls
						finish = "tool_calls"
						if step != 1 && step != 2 && step != 7 {
							delete(delta, "content")
						}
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

			// 2. 默认搜索模式通过省略配置启用，关闭模式显式覆盖。
			p := agent.New()
			p.HTTP(http.MethodGet, "/test/history").Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stored, _, _, err := conversation.List(r.Context(), r.URL.Query().Get("key"), 0)
				entries := make([]json.RawMessage, 0, len(stored))
				for _, item := range stored {
					entries = append(entries, item.Entry)
				}
				if err := errors.Join(err, json.NewEncoder(w).Encode(entries)); err != nil {
					t.Error(err)
				}
			}))
			caller := modelservicecaller.New()
			modelservicecaller.RegisterInspectionTool(caller)

			settings := map[string]any{"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": secret}}}}}, "models": []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024}}, "chat_model": "chat", "mcp_servers": []any{map[string]any{"name": "echo", "transport": "streamable-http", "url": mcpHTTP.URL}}}
			if !search {
				settings["tool_search"] = false
			}
			configuration, _ := json.Marshal(settings)
			harness := plugintest.New(t).Plugin(p).Plugin(caller).Config(p, string(configuration)).Admin("owner").AllowedInstances(p).Start()
			importSkills(t, harness, filepath.Join(skillDir, "example"))
			chat, user := plugintest.Group("search"), plugintest.User{ID: "owner", Name: "小林"}
			first := harness.Text(chat, user, "/ask use the tools")
			if !search {
				first.RequireReply(t, "done")
				return
			}
			if len(first.Sends) != 4 {
				t.Fatalf("body segments = %+v", first.Sends)
			}
			for index, want := range []string{"before", "between", "running", "done"} {
				if first.Sends[index].Text() != want {
					t.Errorf("body %d = %q, want %q", index, first.Sends[index].Text(), want)
				}
			}
			harness.Text(chat, user, "/ask next turn").RequireReply(t, "done")

			// 3. 经测试入口读取 Core 保存的原始条目，核对 tool_calls 序列化与脱敏。
			client := harness.DebugClient()
			get := func(path string) []byte {
				t.Helper()
				request, err := http.NewRequest(http.MethodGet, client.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				request.Host = client.Host
				request.Header.Set("Authorization", "Bearer "+client.Token)
				request.Header.Set("X-Alonabot-Page-Component", "alonabot-agent-official")
				response, err := http.DefaultClient.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				raw, readError := io.ReadAll(response.Body)
				closeError := response.Body.Close()
				if readError != nil || closeError != nil || response.StatusCode != http.StatusOK {
					t.Fatalf("page response: status=%d read=%v close=%v body=%s", response.StatusCode, readError, closeError, raw)
				}
				return raw
			}
			var directory []struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal(get("/api/v3/plugins/alonabot-agent-official/conversations"), &directory); err != nil {
				t.Fatal(err)
			}
			if len(directory) != 1 {
				t.Fatalf("directory=%+v", directory)
			}
			raw := get("/plugins/alonabot-agent-official/test/history?key=" + url.QueryEscape(directory[0].Key))
			if strings.Contains(string(raw), "Reply to the current speaker") {
				t.Error("speaker reminder persisted in history")
			}
			if !strings.Contains(string(raw), `"tool_calls"`) || strings.Contains(string(raw), secret) {
				t.Fatalf("persisted tool history=%s", raw)
			}
			var history []memory.Entry
			if err := json.Unmarshal(raw, &history); err != nil {
				t.Fatal(err)
			}
			var records []memory.ToolCallRecord
			for _, entry := range history {
				records = append(records, entry.ToolCalls...)
			}

			if len(records) != 9 || records[6].Name != "Memory" || records[7].Name != echo || records[8].Status != "error" {
				t.Fatalf("ordered tool records = %+v", records)
			}
			for _, record := range records {
				if len([]rune(record.ArgsSummary)) > 200 || len([]rune(record.ResultSummary)) > 300 {
					t.Fatalf("summary exceeded contract: %+v", record)
				}
			}
			if requests.Load() != 9 || mcpCalls.Load() != 1 {
				t.Fatalf("requests=%d MCP calls=%d", requests.Load(), mcpCalls.Load())
			}

			// 4. 管理后台清除对话后，Core 不再保留该会话的条目。
			manage(t, harness, http.MethodDelete, "/plugins/alonabot-agent-official/pages/api/conversation?key="+url.QueryEscape(directory[0].Key), nil)
			if rest := get("/api/v3/plugins/alonabot-agent-official/conversations"); strings.TrimSpace(string(rest)) != "[]" {
				t.Fatalf("conversation survived clearing: %s", rest)
			}
		})
	}
}
