package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// TestIdleCommands 经 Core 派发验证缺失默认人格时仍可启动并回复空闲命令。
func TestIdleCommands(t *testing.T) {
	chat := startAgent(t, `{"default_persona":"missing"}`, "message.send").group("idle", "member")
	if reply := singleText(t, chat.say("/status")); !strings.Contains(reply, "Status: Idle") || !strings.Contains(reply, "History messages: 0") || !strings.Contains(reply, "estimate unavailable") {
		t.Fatalf("idle status=%q", reply)
	}
	for _, command := range []string{"/stop", "/queue", "/busy"} {
		t.Run(command[1:], func(t *testing.T) {
			if reply := singleText(t, chat.say(command)); !strings.Contains(reply, "no running") {
				t.Errorf("idle reply=%q", reply)
			}
		})
	}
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
			delta = map[string]any{"content": "before-chart", "tool_calls": []any{map[string]any{"index": 0, "id": "rich-1", "type": "function", "function": map[string]any{"name": "send_message", "arguments": `{"parts":[{"type":"image","source":{"https_url":"https://example.com/chart.png"},"caption":"chart"},{"type":"buttons","rows":[[{"label":"Continue"},{"label":"Docs","url":"https://example.com"}]]}]}`}}}}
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
	t.Cleanup(upstream.Close)
	h := startAgent(t, chatConfig(upstream.URL), "message.send", "message.buttons")
	owner := h.group("rich", "owner")

	// 2. 验证分段投递顺序，以及下一轮带回的历史、工具规则与回执。
	first := owner.say("/ask send chart")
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
	second := owner.say("/ask next")
	second.RequireReply(t, "plain reply")
	mu.Lock()
	requestJSON, _ := json.Marshal(requests[2]["messages"])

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
	if !strings.Contains(string(resultJSON), "message_refs") || !strings.Contains(string(resultJSON), "accepted") {
		t.Fatalf("receipt missing: %s", resultJSON)
	}

	// 3. 清空会话后点击旧按钮，核对新输入及点击者权限。
	owner.say("/new")
	clicked := h.group("rich", "reader").click(first.Sends[1], "agent.choice")
	clicked.RequireReply(t, "plain reply")
	mu.Lock()
	last := requests[len(requests)-1]
	lastJSON, _ := json.Marshal(last["messages"])
	lastTools, _ := json.Marshal(last["tools"])
	mu.Unlock()
	if !strings.Contains(string(lastJSON), "Continue") || strings.Contains(string(lastJSON), "before-chart") {
		t.Fatalf("choice/reset request = %s", lastJSON)
	}
	if strings.Contains(string(lastTools), `"name":"execute_shell"`) {
		t.Fatal("choice inherited the original administrator's tools")
	}

	// 4. 引用图片读取失败时，本轮问题和其余引用正文仍进入模型。
	reference := message.ReferenceSegment{
		Ref: message.Ref(groupSID("rich"), "quoted"),
		Snapshot: &message.ForwardItem{Chain: message.Chain{
			message.Text("quoted original"),
			message.ImageSegment{Source: message.MediaSource{HTTPSURL: "https://example.com/quoted.png"}},
			message.Text("readable after failed image"),
		}},
	}
	referenced := owner.send(message.Chain{reference, message.Text("/ask current question")})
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
		h := startAgent(t, `{}`)
		for _, user := range []string{"member", "owner"} {
			chat := h.private(user)
			if reply := chat.say("hello"); len(reply.Sends) != 0 {
				t.Fatalf("%s free chat: %+v", user, reply)
			}
			reply := singleText(t, chat.say("/ask hello"))
			if !strings.Contains(reply, "chat model") || strings.Contains(reply, "/provider") != (user == "owner") {
				t.Fatalf("%s configuration feedback: %q", user, reply)
			}
		}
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
		t.Cleanup(upstream.Close)

		configuration, _ := json.Marshal(map[string]any{
			"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "max_attempts": 1, "api_keys": []any{map[string]any{"key": "test"}}}}},
			"models": []any{
				map[string]any{"name": "primary", "provider": "scripted", "model": "primary-id", "type": "chat", "max_output_tokens": 1024},
				map[string]any{"name": "backup", "provider": "scripted", "model": "backup-id", "type": "chat", "max_output_tokens": 1024},
			},
			"chat_model":           "primary",
			"fallback_chat_models": []string{"backup"},
		})
		h := startAgent(t, string(configuration))
		member := h.group("ops", "member")
		owner := h.private("owner")
		// 群内两种身份都只能看到安全分类。
		public := singleText(t, member.say("/ask hi"))
		if admin := singleText(t, h.group("ops", "owner").say("/ask hi")); admin != public || !strings.Contains(public, "configuration") {
			t.Fatalf("group feedback: member=%q admin=%q", public, admin)
		}
		for _, detail := range []string{"401", "primary", "sk-secret", "internal.example", "Invalid key"} {
			if strings.Contains(public, detail) {
				t.Errorf("group feedback leaked %q: %s", detail, public)
			}
		}

		// 管理员在私聊中看到无标题的脱敏诊断行。
		got := singleText(t, owner.say("/ask hi"))
		for _, want := range []string{public, "HTTP 401", "primary", "[REDACTED]", "[URL]", "API key"} {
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
		fallbackReply := owner.say("/ask fallback")
		if len(fallbackReply.Sends) != 1 || !strings.Contains(fallbackReply.Sends[0].Text(), "Attempts: primary (1x, HTTP 429) → backup (1x, HTTP 503)") {
			t.Fatalf("fallback reply = %+v", fallbackReply.Sends)
		}

		// 流式已输出正文后中断时，区分中途中断提示。
		mu.Lock()
		mode = "interrupted"
		mu.Unlock()
		midReply := member.say("/ask stream")
		if len(midReply.Sends) != 2 || midReply.Sends[0].Text() != "partial" || !strings.Contains(midReply.Sends[1].Text(), "interrupted") {
			t.Fatalf("interrupted sends = %+v", midReply.Sends)
		}
	})
}

func markdownModelConfig(t *testing.T, replies []string, split bool) string {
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
		step := 0
		for _, m := range request.Messages {
			if m.Role == "assistant" {
				if step >= len(replies)-1 || string(m.Content) != fmt.Sprintf("%q", replies[step]) {
					t.Errorf("unexpected history at %d: %s", step, m.Content)
					return
				}
				step++
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		reply := replies[step]
		if split {
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q}}]}`+"\n\n", reply[:2])
			reply = reply[2:]
		}
		_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", reply)
	})
	t.Cleanup(upstream.Close)
	return chatConfig(upstream.URL)
}

// TestStreamMarkdown 经 Core 检查原消息的实体编辑，以及编辑被拒后下一轮读到的原文。
func TestStreamMarkdown(t *testing.T) {
	// 1. 前两轮分别接受和拒绝编辑，第三轮返回纯文本。
	replies := []string{"**first**", "**second**", "plain"}

	config := markdownModelConfig(t, replies, false)
	chat := startStreamMarkdown(t, config).private("alice")

	// 2. 每轮只首发一次，格式编辑使用同一条消息的句柄。
	for i, reply := range replies {
		result := chat.say("/ask next")
		for _, outcome := range result.Outcomes {
			if outcome.Err != nil {
				t.Fatal(outcome.Err)
			}
		}
		sends := result.Sends
		if len(sends) == 0 || sends[0].Op != "send" || sends[0].Text() != reply {
			t.Fatalf("round %d sends = %+v", i, sends)
		}
		if reply == "plain" {
			if len(sends) != 1 {
				t.Fatalf("plain reply edited: %+v", sends)
			}
			continue
		}
		if len(sends) != 2 || sends[1].Op != "edit" || sends[1].Edited != sends[0].Result.Ref() || (sends[1].Err != nil) != (i == 1) {
			t.Fatalf("round %d edit = %+v", i, sends)
		}
		text := sends[1].Chain[0].(message.TextSegment)
		if "**"+text.Text+"**" != reply || len(text.Entities) != 1 || text.Entities[0].Type != message.EntityBold {
			t.Fatalf("formatted text = %+v", text)
		}
	}
}

// TestBufferedMarkdown 经 Core 检查无编辑能力时的首发格式和重发条件。
func TestBufferedMarkdown(t *testing.T) {
	replies := []string{"**first**", "plain", "**rejected**", "**unknown**"}

	config := markdownModelConfig(t, replies, true)
	chat := startBufferedMarkdown(t, config).private("alice")

	for _, reply := range replies {
		result := chat.say("/ask next")
		sends := result.Sends
		// 未知回执可另发错误提示，严禁再次投递原文或格式化正文。
		if reply == "**unknown**" && len(sends) == 2 && sends[1].Text() != "" && !strings.Contains(sends[1].Text(), "unknown") {
			sends = sends[:1]
		}
		want := 1
		if reply == "**rejected**" {
			want = 2
		}
		if len(sends) != want || sends[0].Op != "send" {
			t.Fatalf("%q sends = %+v, outcomes = %+v", reply, sends, result.Outcomes)
		}
		first := sends[0].Chain[0].(message.TextSegment)
		if reply == "plain" {
			if first.Text != reply || len(first.Entities) != 0 {
				t.Fatalf("plain reply = %+v", first)
			}
		} else if "**"+first.Text+"**" != reply || len(first.Entities) != 1 || first.Entities[0].Type != message.EntityBold {
			t.Fatalf("formatted reply = %+v", first)
		}
		if want == 2 && (sends[1].Text() != reply || sends[1].Result.Status != message.SendAccepted) {
			t.Fatalf("fallback = %+v", sends[1])
		}
	}
}
