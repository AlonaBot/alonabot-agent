package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
)

// TestModelServices 经真实 Core、调用方插件与 Provider 验证无密钥请求、指定维度的批量向量、流交付和记忆关闭。
func TestModelServices(t *testing.T) {
	// 1. 脚本化 Provider 返回乱序向量及两段文本，并捕获对话工具。
	var mu sync.Mutex
	var tools json.RawMessage // 由 Provider Handler 写入，主测试读取时持锁。
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.Header["Authorization"]; present {
			t.Error("keyless request sent an authorization header")
		}
		if r.URL.Path == "/systemone" {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			if bytes.Contains(raw, []byte(`"ticket"`)) {
				if !bytes.Contains(raw, []byte(`"ticket":9007199254740993`)) || !bytes.Contains(raw, []byte(`"token":"business"`)) {
					t.Error("object state was modified")
				}
				_, _ = io.WriteString(w, `{"answers":{"red":{"type":"noul","noul":0}}}`)
				return
			}
			var request struct {
				State []struct {
					Text  string
					Image struct{ URL string } `json:"image_url"`
				}
			}
			if err := json.Unmarshal(raw, &request); err != nil || len(request.State) != 2 || request.State[0].Text != "colors" || !strings.HasPrefix(request.State[1].Image.URL, "data:image/") {
				t.Errorf("decision media: %v %v", request, err)
			}
			_, _ = io.WriteString(w, `{"answers":{"red":{"type":"noul","noul":1},"blue":{"type":"refusal"}},"usage":{"input_tokens":12}}`)
			return
		}
		var request struct {
			Dimensions int
			Input      []string
			Tools      json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/embeddings" {
			if request.Dimensions != 2 {
				t.Errorf("embedding dimensions = %d, want 2", request.Dimensions)
			}
			if !reflect.DeepEqual(request.Input, []string{"first", "second"}) {
				t.Errorf("embedding inputs = %v", request.Input)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":2}}`)
			return
		}
		mu.Lock()
		tools = request.Tools
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, text := range []string{"hel", "lo"} {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": text}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	defer upstream.Close()
	p := agent.New()
	configuration, err := json.Marshal(map[string]any{
		"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL}}},
		"models": []any{
			map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024},
			map[string]any{"name": "vision", "provider": "scripted", "model": "vision-id", "type": "decision", "decision_image_input": true},
			map[string]any{"name": "vectors", "provider": "scripted", "model": "embed-id", "type": "embedding", "dimensions": 2},
		},
		"chat_model": "chat", "embedding_model": "vectors", "memory_enabled": false, "tool_search": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 独立调用方通过 SDK 发起模型服务调用，核对交付与最终结果。
	caller := modelservicecaller.New()
	modelservicecaller.RegisterBeforeRun(caller, func(_ *sdk.AgentHookContext, in hook.RunInput) (hook.RunPatch, error) {
		return hook.RunPatch{Skip: in.Metadata["mode"] == "silent"}, nil
	})
	caller.Command("retained").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		handle, err := modelservicecaller.Run(c, turn.Request{Input: message.Chain{message.Text("quiet")}, Metadata: map[string]string{"mode": "silent"}})
		if err != nil {
			return nil, err
		}
		first, err := handle.Result(c)
		if err != nil {
			return nil, err
		}
		restored, err := modelservicecaller.Get(c, handle.ID())
		if err != nil {
			return nil, err
		}
		status, err := restored.Events(c, func(turn.Event) error { return fmt.Errorf("unexpected replay") })
		if err != nil {
			return nil, err
		}
		cancelled, err := restored.Cancel(c)
		if err != nil {
			return nil, err
		}
		second, err := restored.Result(c)
		if err != nil {
			return nil, err
		}
		if status != turn.Silent || cancelled != status || first.Status != status || !reflect.DeepEqual(first, second) {
			return nil, fmt.Errorf("events=%s cancel=%s results=%+v, %+v", status, cancelled, first, second)
		}
		return message.Text("turn retained"), nil
	})
	image := encodeGIF(t, false, false)
	caller.Command("modelservices").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		ref, err := media.Upload(c, bytes.NewReader(image), "image/gif")
		if err != nil {
			return nil, err
		}
		parts := []ai.MediaPart{{Token: ref.Token, MIME: "image/gif"}}
		result, err := modelservicecaller.Decide(c, decide.Request{State: []ai.Part{ai.Text("colors"), ai.Image(parts[0])}, Model: "vision", Questions: map[string]decide.Question{"red": {Type: decide.QuestionYesNo, Instructions: "Red?"}, "blue": {Type: decide.QuestionYesNo, Instructions: "Blue?"}}})
		if err != nil {
			return nil, err
		}
		if parts[0].Token != ref.Token || result.Answers["red"].Probability != 1 || !result.Answers["blue"].Refused || result.InputTokens == nil || *result.InputTokens != 12 {
			return nil, fmt.Errorf("unexpected decision: %+v", result)
		}
		state := struct {
			Ticket int64        `json:"ticket"`
			Media  ai.MediaPart `json:"media"`
		}{9007199254740993, ai.MediaPart{Token: "business", MIME: "image/png"}}
		if _, err := modelservicecaller.Decide(c, decide.Request{State: state, Model: "vision", Questions: map[string]decide.Question{"red": {Type: decide.QuestionYesNo, Instructions: "Red?"}}}); err != nil {
			return nil, err
		}
		embedded, err := modelservicecaller.Embed(c, embedapi.Request{Inputs: []string{"first", "second"}})
		if err != nil {
			return nil, err
		}
		if embedded.Model != "vectors" || !reflect.DeepEqual(embedded.Vectors, [][]float32{{1, 2}, {3, 4}}) || embedded.InputTokens == nil || *embedded.InputTokens != 2 {
			return nil, fmt.Errorf("unexpected embeddings: %+v", embedded)
		}
		var text strings.Builder
		var sequence uint64
		var requestID string
		response, err := modelservicecaller.GenerateStream(c, llm.Request{Messages: []llm.Message{llm.User("hello")}}, func(delta llm.Delta) error {
			if delta.Sequence != sequence || delta.RequestID == "" || requestID != "" && requestID != delta.RequestID {
				return fmt.Errorf("unexpected delta: %+v", delta)
			}
			requestID = delta.RequestID
			sequence++
			text.WriteString(delta.Part.Text)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if sequence != 2 || response.Text() != text.String() || response.Text() != "hello" || response.Model != "chat" {
			return nil, fmt.Errorf("unexpected stream: %+v, deltas=%d", response, sequence)
		}
		return message.Text("model services passed"), nil
	})
	h := plugintest.New(t).
		Plugin(p).
		Plugin(caller).
		Config(p, string(configuration)).
		Admin("owner").
		AllowedInstances(p).
		Start()
	from := time.Now().UnixMilli()
	user := plugintest.User{ID: "owner"}
	h.Text(plugintest.Private(user.ID), user, "/modelservices").RequireReply(t, "model services passed")
	requireModelUsage(t, h, from, "vision", 2, 12)
	requireModelUsage(t, h, from, "vectors", 1, 2)
	h.Text(plugintest.Private(user.ID), user, "/retained").RequireReply(t, "turn retained")

	// 3. 配置文件关闭内置记忆后，真实对话工具目录中没有 Memory。
	reply := h.Text(plugintest.Private(user.ID), user, "/ask hello")
	for _, outcome := range reply.Outcomes {
		if outcome.Err != nil {
			t.Fatalf("conversation failed: %v", outcome.Err)
		}
	}
	if len(reply.Sends) == 0 || reply.Sends[len(reply.Sends)-1].Text() != "hello" {
		t.Fatalf("conversation sends = %+v, want final text %q", reply.Sends, "hello")
	}
	mu.Lock()
	defer mu.Unlock()
	var definitions []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(tools, &definitions); err != nil {
		t.Fatal(err)
	}
	if len(definitions) == 0 {
		t.Fatal("tool definitions are missing")
	}
	for _, definition := range definitions {
		if definition.Function.Name == "Memory" {
			t.Fatalf("Memory is present while disabled: %s", tools)
		}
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
			if reviews.Load() == 0 && !bytes.Contains(raw, []byte("data:image/")) {
				t.Error("review image missing")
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
	defer upstream.Close()
	p := agent.New()
	caller := modelservicecaller.New()
	modelservicecaller.RegisterConfirmedTool(caller, func() { executed.Add(1) })
	settings := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","input_modalities":["image"],"max_output_tokens":1024},{"name":"reviewer","provider":"scripted","model":"reviewer","type":"decision","decision_image_input":true}],"chat_model":"chat","tool_approval_model":"reviewer","tool_search":false}`, upstream.URL)
	builder := plugintest.New(t).Adapter(platform)
	reasons := []string{"unknown", "refusal", "tie", "bad distribution", "invalid"}
	replyPattern := regexp.MustCompile(`(?:拒绝|Deny) [A-Za-z0-9]+`)
	if platform == "onebot11" {
		settings = strings.Replace(settings, `"type":"decision","decision_image_input":true`, `"type":"chat","max_output_tokens":1024,"input_modalities":["image"]`, 1)
		builder.Capabilities("message.send")
		reasons = reasons[:1]
	}
	prompts := make(chan plugintest.Sent, 1)
	behavior := plugintest.Behavior{Send: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		if replyPattern.MatchString(call.Chain.Text()) {
			prompts <- plugintest.Sent{Chain: call.Chain}
		}
		for _, seg := range call.Chain {
			if _, ok := seg.(message.ButtonsSegment); ok {
				prompts <- plugintest.Sent{To: call.To, Chain: call.Chain, Result: call.SendResult}
			}
		}
		return call.SendResult, nil
	}}
	h := builder.Operations(behavior).Plugin(p).Plugin(caller).Config(p, settings).Admin("owner").AllowedInstances(p).Start()
	for step := int32(1); step <= 2; step++ {
		chain := message.Chain{message.Text("/ask review fixture")}
		if step == 1 {
			source := h.Fixture(plugintest.InstanceID, "picture", plugintest.Media{Data: encodeGIF(t, false, false), MIME: "image/gif", Filename: "picture.gif"})
			chain = append(chain, message.ImageSegment{Source: source})
		}
		reply := h.Message(plugintest.Private("owner"), plugintest.User{ID: "owner"}, chain)
		if reviews.Load() != step || executed.Load() != 1 || len(reply.Sends) != 1 {
			t.Fatalf("step %d: reviews=%d executed=%d reply=%+v", step, reviews.Load(), executed.Load(), reply)
		}
	}

	user := plugintest.User{ID: "owner"}
	for _, reason := range reasons {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		pending := h.Submit(plugintest.Private("owner"), user, message.Text("/ask review fixture"))
		select {
		case sent := <-prompts:
			if platform == "onebot11" {
				h.Text(plugintest.Private("owner"), user, replyPattern.FindString(sent.Text()))
			} else {
				h.Click(user, sent, "deny")
			}
		case <-ctx.Done():
			cancel()
			t.Fatalf("missing confirmation for %s", reason)
		}
		_, err := pending.Wait(ctx)
		cancel()
		if err != nil || executed.Load() != 1 {
			t.Fatalf("%s: executed=%d err=%v", reason, executed.Load(), err)
		}
	}
}
