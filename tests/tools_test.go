package agent_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/message"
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

			var issued []toolOperation
			var issuedMu sync.Mutex
			var prefix atomic.Value
			var replayed atomic.Bool
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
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
				step := "initial"
				for _, m := range request.Messages {
					if m.Role == "tool" {
						step = m.ToolCallID
					}
					if m.Role == "user" && strings.Contains(m.Content, "next turn") {
						step = "replay"
					}
				}

				definitions := map[string]json.RawMessage{}
				for _, tool := range request.Tools {
					definitions[tool.Function.Name] = tool.Function.Parameters
				}
				if step == "initial" {
					last := len(request.Messages) - 1
					_, reminder, ok := strings.Cut(request.Messages[last].Content, "use the tools")
					if !ok || request.Messages[last].Role != "user" || !strings.Contains(reminder, `speaker_id="owner"`) || !strings.Contains(reminder, "小林") {
						t.Error("missing group speaker context after input")
					}
				}
				var system strings.Builder
				for _, entry := range request.Messages {
					if entry.Role == "system" {
						system.WriteString(entry.Content)
					}
				}
				// 搜索、加载和跨轮恢复只改变消息，常驻工具的顺序、定义和系统规则保持一致。
				tools, err := json.Marshal(request.Tools)
				if err != nil {
					t.Error(err)
					return
				}
				current := string(tools) + system.String()
				if step == "initial" {
					prefix.Store(current)
				} else if prefix.Load() != current {
					t.Errorf("tool or system prefix changed at step %s", step)
				}
				for _, name := range []string{"execute_shell", "read_file", "apply_patch", "send_message", "get_message_format", "list_skill", "load_skill", "schedule_task", "list_tasks", "cancel_task"} {
					if _, ok := definitions[name]; !ok {
						t.Errorf("builtin %s is missing at step %s", name, step)
					}
				}
				if _, ok := definitions["write_memory"]; ok {
					t.Errorf("builtin Memory should be hidden at step %s", step)
				}
				if search {
					if _, ok := definitions["search_tool"]; !ok {
						t.Error("ToolSearch is missing")
					}
					if step == "initial" && (!strings.Contains(system.String(), "<available-deferred-tools>") || !strings.Contains(system.String(), echo) || !strings.Contains(system.String(), external)) {
						t.Errorf("deferred directory = %s", system.String())
					}
					if strings.Contains(system.String(), "external_schema_marker") {
						t.Error("deferred schema leaked into the system prompt")
					}
					if definitions["call_tool"] == nil {
						t.Error("CallDeferred is missing")
					}
					for _, name := range []string{echo, weather, external} {
						if definitions[name] != nil {
							t.Errorf("deferred tool %s leaked into the provider list", name)
						}
					}
				} else {
					if definitions["search_tool"] != nil || strings.Contains(system.String(), "<available-deferred-tools>") {
						t.Error("search disabled but search metadata was injected")
					}
					for _, name := range []string{echo, weather, external} {
						if definitions[name] == nil {
							t.Errorf("external definition %s is missing", name)
						}
					}
				}
				call := func(index int, id, name, args string) map[string]any {
					operation := toolOperation{Name: name, Status: "ok"}
					switch name {
					case "call_tool":
						var target struct{ Name, Arguments string }
						if err := json.Unmarshal([]byte(args), &target); err != nil {
							t.Error(err)
						}
						operation.Name = target.Name
						if err := json.Unmarshal([]byte(strings.ReplaceAll(target.Arguments, secret, "[REDACTED]")), &operation.Args); err != nil {
							t.Error(err)
						}
					default:
						if name == external {
							operation.Status = "error"
						}
						if err := json.Unmarshal([]byte(args), &operation.Args); err != nil {
							t.Error(err)
						}
					}
					issuedMu.Lock()
					issued = append(issued, operation)
					issuedMu.Unlock()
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
						if m.Role == "tool" && m.ToolCallID == step && step != "failure" {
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
					case "initial":
						delta["content"] = "before"
						calls = []any{call(0, "select", "search_tool", `{"query":"select:mcp__echo__echo"}`)}
					case "select":
						if !strings.Contains(string(loaded[echo]), "external_schema_marker") {
							t.Error("exact readable selection did not load echo")
						}
						delta["content"] = "between"
						calls = []any{call(0, "chinese", "search_tool", `{"query":"+查询天气 +"}`)}
					case "chinese":
						if loaded[weather] == nil {
							t.Error("Chinese fragment query did not load weather")
						}
						calls = []any{call(0, "english", "search_tool", `{"query":"+weather forecast"}`)}
					case "english":
						if loaded[weather] == nil {
							t.Error("English query did not load weather")
						}
						calls = []any{call(0, "browse", "search_tool", `{"query":"*","max_results":1}`)}
					case "browse":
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
						calls = []any{call(0, "next", "search_tool", `{"query":"*","cursor":"1","max_results":1}`)}
					case "next":
						if len(loaded) != 1 {
							t.Errorf("next page tools=%v", loaded)
						}
						calls = []any{call(0, "original", "search_tool", `{"query":"select:model-service-caller/inspect,mcp/echo/echo"}`)}
					case "original":
						if loaded[external] == nil || loaded[echo] == nil {
							t.Error("selection by original name did not load both definitions")
						}
						delta["content"] = "running"
						calls = []any{call(0, "echo", "call_tool", `{"name":"mcp__echo__echo","arguments":"{\"external_schema_marker\":\"`+secret+`\"}"}`), call(1, "failure", external, `{}`)}
					case "failure":
						if strings.Contains(restored.String(), "[Saved notes of this chat") || strings.Contains(restored.String(), "[Saved profile of the current speaker") {
							t.Error("memory changed during the tool loop")
						}
					case "replay", "rediscover":
						// 重新搜索历史工具时，工具调用前的定义仍须保留。
						if step == "replay" {
							calls = []any{call(0, "rediscover", "search_tool", `{"query":"select:mcp__echo__echo"}`)}
						} else {
							replayed.Store(true)
						}
						for _, name := range []string{echo, weather, external} {
							if !strings.Contains(restored.String(), name+": ") {
								t.Errorf("retained tool %s was not restored", name)
							}
						}
						raw, _ := json.Marshal(request.Messages)
						text := string(raw)
						for _, fragment := range []string{"[Tool mcp__echo__echo", "[Tool " + external, "fixture inspection failed", "error,"} {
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
						if step != "initial" && step != "select" && step != "original" {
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
			})
			t.Cleanup(upstream.Close)

			// 2. 默认目录省略记忆设置，完整目录显式关闭记忆。
			settings := map[string]any{"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": secret}}}}}, "models": []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024}}, "chat_model": "chat", "mcp_servers": []any{map[string]any{"name": "echo", "transport": "streamable-http", "url": mcpHTTP.URL}}}
			if !search {
				settings["tool_search"] = false
				settings["memory_enabled"] = false
			}
			configuration, _ := json.Marshal(settings)

			h := startHistory(t, string(configuration), true)
			importSkills(h, filepath.Join(skillDir, "example"))
			chat := h.groupAs("search", "owner", "小林")
			first := chat.say("/ask use the tools")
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
			chat.say("/ask next turn").RequireReply(t, "done")

			// 3. 对照脚本实际发出的调用，逐条核验持久化顺序、参数和终态。
			key := h.conversationKey()
			issuedMu.Lock()
			expected := issued
			issuedMu.Unlock()
			requireToolHistory(t, h.history(key), expected, secret, echo, external)
			if !replayed.Load() || mcpCalls.Load() != 1 {
				t.Fatalf("replay=%t MCP calls=%d", replayed.Load(), mcpCalls.Load())
			}

			// 4. 管理页清空后，Core 目录与原始条目同步消失。
			h.clear(key)
			requireCleared(t, h)
			if rest := h.history(key); string(bytes.TrimSpace(rest)) != "[]" {
				t.Fatalf("entries survived reset: %s", rest)
			}
		})
	}
}

// toolOperation 以工具名和参数区分连续多次搜索，状态对应实际执行的目标。
type toolOperation struct {
	Name, Status string
	Args         map[string]any
}

// requireToolHistory 只解析对外重放所需的摘要，不依赖会话条目的分组方式。
func requireToolHistory(t *testing.T, raw []byte, expected []toolOperation, secret, echo, external string) {
	t.Helper()
	if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte(`(speaker_id=`)) {
		t.Fatal("credential or speaker reminder persisted in history")
	}
	var entries []struct {
		Calls []struct {
			Name, Status string
			Args         string `json:"args_summary"`
			Result       string `json:"result_summary"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	const maxArgs, maxResult = 200, 300
	var actual []toolOperation
	for _, entry := range entries {
		for _, call := range entry.Calls {
			if len([]rune(call.Args)) > maxArgs || len([]rune(call.Result)) > maxResult {
				t.Errorf("summary exceeded contract: %+v", call)
			}
			operation := toolOperation{Name: call.Name, Status: call.Status}
			if err := json.Unmarshal([]byte(call.Args), &operation.Args); err != nil {
				t.Fatalf("%s arguments=%q: %v", call.Name, call.Args, err)
			}
			actual = append(actual, operation)
			if call.Name == echo && !strings.Contains(call.Result, "[REDACTED]") {
				t.Errorf("missing redacted echo result: %s", call.Result)
			}
			if call.Name == external && !strings.Contains(call.Result, "fixture inspection failed") {
				t.Errorf("missing inspection failure: %s", call.Result)
			}
		}
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("stored operations=%+v, want %+v", actual, expected)
	}
}

// TestToolApproval 验证确认策略下的实际派发次数以及模型拒绝时的终止行为。
func TestToolApproval(t *testing.T) {
	for _, platform := range []string{"telegram", "onebot11"} {
		t.Run(platform, func(t *testing.T) { testToolApproval(t, platform) })
	}
}

// testToolApproval 在按钮平台使用专用决策模型，在文本平台使用对话模型。
func testToolApproval(t *testing.T, platform string) {
	var calls, reviews, executed atomic.Int32
	directImage := markedPNG(t)
	encoded := []byte("data:image/png;base64," + base64.StdEncoding.EncodeToString(directImage))
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if platform == "onebot11" && bytes.Contains(raw, []byte(`"model":"reviewer"`)) {
			choice := reviews.Add(1)
			answer := `{"approval":{"allow":0,"deny":0,"unknown":1}}`
			switch choice {
			case 1:
				answer = `{"approval":{"allow":1,"deny":0,"unknown":0}}`
			case 2:
				answer = `{"approval":{"allow":0,"deny":1,"unknown":0}}`
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", answer)
			return
		}
		if r.URL.Path == "/systemone" {
			if err != nil || !bytes.Contains(raw, []byte("review fixture")) || !bytes.Contains(raw, []byte("model-service-caller")) {
				t.Errorf("approval context: %s %v", raw, err)
			}
			if reviews.Load() == 0 && (bytes.Count(raw, []byte("data:image/")) != 1 || !bytes.Contains(raw, encoded) || bytes.Contains(raw, []byte("forwarded-approval")) || bytes.Contains(raw, []byte("quoted-approval"))) {
				t.Error("review must include only the direct image and text")
			}
			switch reviews.Add(1) {
			case 1:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"choice","choice":"allow","probabilities":{"allow":0.4,"deny":0.3,"unknown":0.3}}}}`)
			case 2:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"choice","choice":"deny","probabilities":{"allow":0,"deny":1,"unknown":0}}}}`)
			case 3:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"choice","choice":"unknown","probabilities":{"allow":0,"deny":0,"unknown":1}}}}`)
			case 4:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"refusal"}}}`)
			case 6:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"choice","choice":"allow","probabilities":{"allow":0.8,"deny":0.7,"unknown":0.1}}}}`)
			case 5:
				_, _ = io.WriteString(w, `{"answers":{"approval":{"type":"choice","choice":"allow","probabilities":{"allow":0.5,"deny":0.5,"unknown":0}}}}`)
			default:
				_, _ = io.WriteString(w, `{"answers":{}}`)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1)%2 == 1 {
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"plugin__model_service_caller__review","arguments":"{}"}}]}}]}`+"\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	})
	t.Cleanup(upstream.Close)
	settings := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","input_modalities":["image"],"max_output_tokens":1024},{"name":"reviewer","provider":"scripted","model":"reviewer","type":"decision","decision_image_input":true}],"chat_model":"chat","tool_approval_model":"reviewer","tool_search":false}`, upstream.URL)
	reasons := []string{"unknown", "refusal", "tie", "bad distribution", "invalid"}
	if platform == "onebot11" {
		settings = strings.Replace(settings, `"type":"decision","decision_image_input":true`, `"type":"chat","max_output_tokens":1024,"input_modalities":["image"]`, 1)

		reasons = reasons[:1]
	}
	h, deny := startApproval(t, platform, settings, func() { executed.Add(1) })
	chat := h.private("owner")
	for step := int32(1); step <= 2; step++ {
		chain := message.Chain{message.Text("/ask review fixture")}
		if step == 1 {
			direct := message.Image(h.attachment("picture.png", "image/png", directImage))
			nested := message.Image(h.attachment("forward.gif", "image/gif", encodeGIF(t, true)))
			quote := message.ReferenceSegment{Ref: message.Ref(privateSID("owner"), "quoted"), Snapshot: &message.ForwardItem{Chain: message.Chain{message.Text("quoted-approval")}}}
			chain = append(chain, quote, message.Forward(message.ForwardItem{Chain: message.Chain{message.Text("forwarded-approval"), nested}}), direct)
		}
		reply := chat.send(chain)
		if reviews.Load() != step || executed.Load() != 1 || len(reply.Sends) != 1 {
			t.Fatalf("step %d: reviews=%d executed=%d reply=%+v", step, reviews.Load(), executed.Load(), reply)
		}
	}

	// 附件无法完整纳入审批时必须由用户确认，审批模型不接收残缺请求。
	incomplete := map[string]message.Segment{
		"file":  message.File(h.attachment("report.txt", "text/plain", []byte("report")), "report.txt"),
		"voice": message.Voice(h.attachment("memo.ogg", "audio/ogg", []byte("memo"))),
		"video": message.Video(h.attachment("clip.mp4", "video/mp4", []byte("clip"))),
	}
	for reason := range incomplete {
		reasons = append(reasons, reason)
	}
	for _, reason := range reasons {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		chain := message.Chain{message.Text("/ask review fixture")}
		wantReviews := reviews.Load() + 1
		if segment, ok := incomplete[reason]; ok {
			wantReviews--
			chain = append(chain, segment)
		}
		pending := chat.submit(chain)
		if err := deny(ctx); err != nil {
			cancel()
			t.Fatalf("missing confirmation for %s: %v", reason, err)
		}
		_, err := pending(ctx)
		cancel()
		if err != nil || executed.Load() != 1 {
			t.Fatalf("%s: executed=%d err=%v", reason, executed.Load(), err)
		}
		if got := reviews.Load(); got != wantReviews {
			t.Errorf("%s: reviews=%d, want %d", reason, got, wantReviews)
		}
	}
	// 直接图片读取失败时，入站流程在触发模型和工具之前终止。
	before := calls.Load()
	broken := message.Image(h.attachment("broken.gif", "image/gif", []byte("GIF89a broken")))
	reply := singleText(t, chat.send(message.Chain{message.Text("/ask review fixture"), broken}))
	if !strings.Contains(reply, "media") || calls.Load() != before || executed.Load() != 1 {
		t.Fatalf("unreadable image: reply=%q calls=%d executed=%d", reply, calls.Load(), executed.Load())
	}

}

// TestFileAccess 通过 Core 策略和真实文件验证管理员读写、拒绝和非管理员目录。
func TestFileAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	var step atomic.Int32
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		names := map[string]bool{}
		for _, tool := range request.Tools {
			names[tool.Function.Name] = true
		}
		n := step.Add(1)
		if names["read_file"] != (n <= 4) || names["apply_patch"] != (n <= 3) {
			t.Errorf("step %d: %v", n, names)
		}
		if n == 2 {
			found := false
			for _, m := range request.Messages {
				if m.Role == "tool" && m.Content == "before" {
					found = true
				}
			}
			if !found {
				t.Error("file contents missing")
			}
		}
		if n > 2 {
			answer(w, "done")
			return
		}
		name := "read_file"
		args := map[string]string{"path": path}
		if n == 2 {
			name = "apply_patch"
			args["old_string"] = "before"
			args["new_string"] = "after"
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", n, name, raw)
	})
	t.Cleanup(upstream.Close)
	h := startAgent(t, chatConfig(upstream.URL))
	policy := func(value string) {
		h.manage("PUT", "/api/v1/tools/policies", map[string]any{"plugin_id": "alonabot-agent-official", "service": "agent/apply_patch", "policy": value})
	}
	policy("allow")
	owner := h.private("owner")
	owner.say("/ask change file")
	if got, err := os.ReadFile(path); err != nil || string(got) != "after" {
		t.Fatalf("file %q: %v", got, err)
	}
	policy("deny")
	owner.say("/ask check policy")
	h.private("guest").say("/ask check access")
	if step.Load() != 5 {
		t.Fatalf("requests = %d", step.Load())
	}
}
