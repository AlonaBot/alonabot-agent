package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// currentTimePrefix 标识模型请求末尾的时间提示。
const currentTimePrefix = "[Current time: "

// TestMain 阻止激活时访问真实 models.dev，保留本地模拟供应商的直连。
func TestMain(m *testing.M) {
	if err := os.Setenv("HTTPS_PROXY", "http://127.0.0.1:1"); err != nil {
		panic(err)
	}
	if err := os.Setenv("NO_PROXY", "localhost,127.0.0.1,::1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// TestRichMessages 经真实 Core、Agent 与脚本化 Provider 验证分段、回执、历史和按钮主路径。
func TestRichMessages(t *testing.T) {
	// 1. Provider 按请求次序返回正文、富消息调用和后续正文，供真实 Agent 消费。
	var mu sync.Mutex // 保护 Handler 与测试共享的 requests。
	var requests []map[string]any
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		step := len(requests)
		requests = append(requests, request)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		delta := map[string]any{"content": "plain reply"}
		finish := "stop"
		switch step {
		case 0:
			delta = map[string]any{"content": "before-chart", "tool_calls": []any{map[string]any{"index": 0, "id": "rich-1", "type": "function", "function": map[string]any{"name": "SendMessage", "arguments": `{"parts":[{"type":"image","source":{"https_url":"https://example.com/chart.png"},"caption":"chart"},{"type":"buttons","rows":[[{"label":"Continue"},{"label":"Docs","url":"https://example.com"}]]}]}`}}}}
			finish = "tool_calls"
		case 1:
			delta = map[string]any{"content": "after-chart"}
		}
		chunk, _ := json.Marshal(map[string]any{"id": "scripted", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
		end, _ := json.Marshal(map[string]any{"id": "scripted", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}})
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk, end); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	p := agent.New()
	configuration, _ := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models":    []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024}}, "chat_model": "chat",
	})
	h := plugintest.New(t).
		Plugin(p).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Capabilities("message.send", "message.buttons").
		Start()
	chat := plugintest.Group("rich")
	owner := plugintest.User{ID: "owner"}

	// 2. 验证分段投递顺序，以及下一轮带回的历史、工具规则与回执。
	first := h.Text(chat, owner, "/ask send chart")
	for _, outcome := range first.Outcomes {
		if outcome.Err != nil {
			t.Fatalf("first round: %v", outcome.Err)
		}
	}
	if len(first.Sends) != 3 || first.Sends[0].Text() != "before-chart" || first.Sends[2].Text() != "after-chart" {
		t.Fatalf("delivery order = %+v", first.Sends)
	}
	if _, ok := first.Sends[1].Chain[0].(message.ImageSegment); !ok {
		t.Fatalf("middle delivery = %#v", first.Sends[1].Chain)
	}
	buttons := first.Sends[1].Chain[1].(message.ButtonsSegment)
	if buttons.Rows[0][0].Value != `"Continue"` || buttons.Rows[0][1].URL != "https://example.com" {
		t.Fatalf("buttons = %#v", buttons.Rows)
	}
	second := h.Text(chat, owner, "/ask next")
	second.RequireReply(t, "plain reply")
	mu.Lock()
	requestJSON, _ := json.Marshal(requests[2]["messages"])
	toolJSON, _ := json.Marshal(requests[0]["tools"])
	resultJSON, _ := json.Marshal(requests[1]["messages"])
	mu.Unlock()
	var exchange []struct{ Role, Content string }
	if err := json.Unmarshal(resultJSON, &exchange); err != nil {
		t.Fatal(err)
	}
	timeIndex := len(exchange) - 1
	if timeIndex < 1 || exchange[timeIndex-1].Role != "tool" ||
		exchange[timeIndex].Role != "user" || !strings.HasPrefix(exchange[timeIndex].Content, currentTimePrefix) ||
		strings.Count(string(resultJSON), currentTimePrefix) != 1 {
		t.Fatalf("expected one time prompt after tool results: %s", resultJSON)
	}
	var replay []struct{ Role, Content string }
	if err := json.Unmarshal(requestJSON, &replay); err != nil {
		t.Fatal(err)
	}
	for _, m := range replay {
		if strings.Contains(m.Content, "[image] chart") && (m.Role != "user" || !strings.Contains(m.Content, "[Message delivery]") || !strings.Contains(m.Content, "message_refs")) {
			t.Fatalf("rich record = %+v", m)
		}
		if m.Role == "assistant" && (strings.Contains(m.Content, "message_refs") || strings.Contains(m.Content, "[Tool ")) {
			t.Fatalf("assistant replay = %+v", m)
		}
	}
	history := string(requestJSON)
	if strings.Count(history, currentTimePrefix) != 1 {
		t.Fatal("previous time prompt leaked into history")
	}
	before, rich, after := strings.Index(history, "before-chart"), strings.Index(history, "[image] chart"), strings.Index(history, "after-chart")
	if before < 0 || rich <= before || after <= rich {
		t.Fatalf("history order = %s", history)
	}
	for _, rule := range []string{"sent automatically to the current chat", "SendMessage only for rich messages", "Do not repeat", "resend_safe", "unknown", "GetMessageFormat"} {
		if !strings.Contains(string(toolJSON), rule) {
			t.Fatalf("tool rule %q missing", rule)
		}
	}
	if !strings.Contains(string(resultJSON), "message_refs") || !strings.Contains(string(resultJSON), "accepted") {
		t.Fatalf("receipt missing: %s", resultJSON)
	}

	// 3. 清空会话后点击旧按钮，核对新输入及点击者权限。
	h.Text(chat, owner, "/new")
	clicked := h.Click(plugintest.User{ID: "reader"}, first.Sends[1], "agent.choice")
	clicked.RequireReply(t, "plain reply")
	mu.Lock()
	last := requests[len(requests)-1]
	lastJSON, _ := json.Marshal(last["messages"])
	lastTools, _ := json.Marshal(last["tools"])
	mu.Unlock()
	if !strings.Contains(string(lastJSON), "Continue") || strings.Contains(string(lastJSON), "before-chart") {
		t.Fatalf("choice/reset request = %s", lastJSON)
	}
	if strings.Contains(string(lastTools), "Run a shell command") {
		t.Fatal("choice inherited the original administrator's tools")
	}

	// 4. 引用图片读取失败时，本轮问题和其余引用正文仍进入模型。
	reference := message.ReferenceSegment{
		Ref: message.Ref(message.SID(plugintest.InstanceID, message.ChatGroup, "rich", ""), "quoted"),
		Snapshot: &message.ForwardItem{Chain: message.Chain{
			message.Text("quoted original"),
			message.ImageSegment{Source: message.MediaSource{HTTPSURL: "https://example.com/quoted.png"}},
			message.Text("readable after failed image"),
		}},
	}
	referenced := h.Message(chat, owner, message.Chain{reference, message.Text("/ask current question")})
	referenced.RequireReply(t, "plain reply")
	mu.Lock()
	lastJSON, _ = json.Marshal(requests[len(requests)-1]["messages"])
	mu.Unlock()
	for _, text := range []string{"current question", "quoted original", "readable after failed image", "unavailable"} {
		if !strings.Contains(string(lastJSON), text) {
			t.Fatalf("reference input lost %q: %s", text, lastJSON)
		}
	}
	if strings.Count(string(lastJSON), "quoted original") != 1 || strings.Contains(string(lastJSON), "/ask") {
		t.Fatalf("reference repeated or command prefix retained: %s", lastJSON)
	}
}

// TestErrorFeedbackAndUnconfiguredSilence 经真实 Core 与脚本化 Provider 验证未配模型静默与分级错误反馈。
func TestErrorFeedbackAndUnconfiguredSilence(t *testing.T) {
	// 1. 未配置对话模型时，自由对话静默，显式 /ask 按身份提示。
	t.Run("unconfigured_model", func(t *testing.T) {
		p := agent.New()
		h := plugintest.New(t).
			Plugin(p).
			Config(p, `{}`).
			Admin("owner").
			AllowedInstances(p).
			Start()
		owner := plugintest.User{ID: "owner"}
		member := plugintest.User{ID: "member"}

		freeMember := h.Text(plugintest.Private(member.ID), member, "hello")
		if len(freeMember.Sends) != 0 {
			t.Fatalf("unconfigured free chat for member sent %+v, want silence", freeMember.Sends)
		}
		freeOwner := h.Text(plugintest.Private(owner.ID), owner, "hello")
		if len(freeOwner.Sends) != 0 {
			t.Fatalf("unconfigured free chat for owner sent %+v, want silence", freeOwner.Sends)
		}
		h.Text(plugintest.Private(member.ID), member, "/ask hello").RequireReply(t, "No chat model is enabled right now.")
		h.Text(plugintest.Private(owner.ID), owner, "/ask hello").RequireReply(t, "No chat model is configured yet. Add and select one in WebUI Models, or switch with /provider.")
	})

	// 2. Provider 失败时按身份分级展示，并对管理员摘要脱敏、展示回退链与中途中断状态。
	t.Run("tiered_provider_errors", func(t *testing.T) {
		var mu sync.Mutex
		mode := "auth"
		upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
			var request map[string]any
			_ = json.NewDecoder(r.Body).Decode(&request)
			model, _ := request["model"].(string)
			mu.Lock()
			current := mode
			mu.Unlock()
			switch current {
			case "auth":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid key sk-secret12345678 at https://internal.example/v1"}}`))
			case "fallback":
				w.Header().Set("Content-Type", "application/json")
				if model == "primary-id" {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":{"message":"rate limit reached"}}`))
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"backend down"}}`))
			case "interrupted":
				w.Header().Set("Content-Type", "text/event-stream")
				chunk, _ := json.Marshal(map[string]any{"id": "mid", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "partial"}, "finish_reason": nil}}})
				_, _ = fmt.Fprintf(w, "data: %s\n\ndata: {\"error\":{\"message\":\"stream dropped\"}}\n\n", chunk)
			}
		})
		defer upstream.Close()

		p := agent.New()
		configuration, _ := json.Marshal(map[string]any{
			"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "max_attempts": 1, "api_keys": []any{map[string]any{"key": "test"}}}}},
			"models": []any{
				map[string]any{"name": "primary", "provider": "scripted", "model": "primary-id", "type": "chat", "max_output_tokens": 1024},
				map[string]any{"name": "backup", "provider": "scripted", "model": "backup-id", "type": "chat", "max_output_tokens": 1024},
			},
			"chat_model":           "primary",
			"fallback_chat_models": []string{"backup"},
		})
		h := plugintest.New(t).
			Plugin(p).
			Config(p, string(configuration)).
			Admin("owner").
			AllowedInstances(p).
			Start()
		group := plugintest.Group("ops")
		owner := plugintest.User{ID: "owner"}
		member := plugintest.User{ID: "member"}

		// 普通用户只看到安全分类提示，不泄露模型名或状态码。
		memberReply := h.Text(group, member, "/ask hi")
		if len(memberReply.Sends) != 1 || memberReply.Sends[0].Text() != "The chat model configuration is invalid. Please ask an administrator to check it." {
			t.Fatalf("member sends = %+v", memberReply.Sends)
		}

		// 群聊回复所有成员可见，管理员也只看到安全分类提示。
		adminGroupReply := h.Text(group, owner, "/ask hi")
		if len(adminGroupReply.Sends) != 1 || adminGroupReply.Sends[0].Text() != "The chat model configuration is invalid. Please ask an administrator to check it." {
			t.Fatalf("admin group sends = %+v", adminGroupReply.Sends)
		}

		// 管理员在私聊中看到无标题的脱敏诊断行。
		adminReply := h.Text(plugintest.Private(owner.ID), owner, "/ask hi")
		if len(adminReply.Sends) != 1 {
			t.Fatalf("admin sends = %+v, want 1", adminReply.Sends)
		}
		got := adminReply.Sends[0].Text()
		for _, want := range []string{
			"The chat model configuration is invalid. Please ask an administrator to check it.",
			"Cause: model authentication failed (HTTP 401)",
			"Attempts: primary (1x, HTTP 401)",
			"Detail: Invalid key [REDACTED] at [URL]",
			"Hint: Check the provider API key and permissions in WebUI Models.",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("admin reply missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "sk-secret12345678") || strings.Contains(got, "https://internal.example") {
			t.Fatalf("admin reply leaked secret or URL:\n%s", got)
		}

		// 回退链全部失败时，管理员看到完整回退顺序。
		mu.Lock()
		mode = "fallback"
		mu.Unlock()
		fallbackReply := h.Text(plugintest.Private(owner.ID), owner, "/ask fallback")
		if len(fallbackReply.Sends) != 1 || !strings.Contains(fallbackReply.Sends[0].Text(), "Attempts: primary (1x, HTTP 429) → backup (1x, HTTP 503)") {
			t.Fatalf("fallback reply = %+v", fallbackReply.Sends)
		}

		// 流式已输出正文后中断时，区分中途中断提示。
		mu.Lock()
		mode = "interrupted"
		mu.Unlock()
		midReply := h.Text(group, member, "/ask stream")
		if len(midReply.Sends) != 2 || midReply.Sends[0].Text() != "partial" || midReply.Sends[1].Text() != "The reply was interrupted before completing. Please try again." {
			t.Fatalf("interrupted sends = %+v", midReply.Sends)
		}
	})
}

// scriptedProvider 将激活时的模型发现与按调用顺序编排的生成请求分开。
func scriptedProvider(generate http.HandlerFunc) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"data":[]}`) })
	mux.HandleFunc("/", generate)
	return httptest.NewServer(mux)
}
