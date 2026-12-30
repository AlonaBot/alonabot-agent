package agent_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
)

// TestOrderedMedia 经 Core 和 Agent 验证图文顺序、流式回执与原聊天的发送授权。
func TestOrderedMedia(t *testing.T) {
	image := encodeGIF(t, false, false)
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, `{"models":[]}`)
			return
		}
		var body struct {
			Contents []struct {
				Parts []struct {
					Text       string
					InlineData *struct{ Data []byte }
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Contents) == 0 {
			t.Errorf("decode input: %v", err)
			w.WriteHeader(400)
			return
		}
		parts := body.Contents[0].Parts
		if len(parts) > 0 && strings.Contains(parts[0].Text, "[Turn session=") {
			parts = parts[1:]
		}
		for _, part := range parts {
			if strings.Contains(part.Text, "image unavailable") {
				t.Error("attached image marked unavailable")
			}
		}
		if len(parts) < 4 || parts[0].Text != "rewritten" || parts[1].InlineData == nil || !strings.HasSuffix(parts[2].Text, "between") || parts[3].InlineData == nil {
			t.Errorf("unexpected part order: %+v", parts)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/gif\",\"data\":%q}},{\"text\":\"done\"}]},\"finishReason\":\"STOP\"}]}\n\n", base64.StdEncoding.EncodeToString(image))
	})
	defer upstream.Close()
	p, caller := agent.New(), modelservicecaller.New()
	modelservicecaller.RegisterHooks(caller, func(_ *sdk.AgentHookContext, in hook.RequestInput) (hook.RequestPatch, error) {
		messages := in.Request.Messages
		for _, m := range messages {
			for _, p := range m.Content {
				if p.Media != nil && p.Media.Token != "" {
					return hook.RequestPatch{}, fmt.Errorf("media token visible in hook")
				}
			}
			if len(m.Content) > 0 && m.Content[0].Text == "before" {
				m.Content[0].Text = "rewritten"
			}
		}
		return hook.RequestPatch{Messages: &messages}, nil
	}, func(_ *sdk.AgentHookContext, out hook.RunOutcome) error {
		for _, p := range out.Result.Content {
			if p.Media != nil && p.Media.Token != "" {
				t.Error("output token visible in hook")
			}
		}
		return nil
	})
	caller.Command("ordered").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		ref, err := media.Upload(c, bytes.NewReader(image), "image/gif")
		if err != nil {
			return nil, err
		}
		picture := message.Image(message.MediaSource{MediaRef: ref.Token, MIME: ref.MIME})
		input := message.Chain{message.Text("before"), picture, message.Text("between"), picture}
		syncResponse, err := modelservicecaller.Generate(c, llm.Request{Messages: []llm.Message{llm.User(input)}})
		if err != nil {
			return nil, err
		}
		if len(syncResponse.Content) != 2 || syncResponse.Content[0].Media == nil || syncResponse.Text() != "done" {
			return nil, fmt.Errorf("invalid synchronous content")
		}
		var delivered []ai.Part
		response, err := llm.GenerateStream(c, input, func(delta llm.Delta) error { delivered = append(delivered, delta.Part); return nil })
		if err != nil {
			return nil, err
		}
		if len(delivered) != 2 || delivered[0].Media == nil || response.Text() != "done" || !ai.Equal(delivered, response.Content) {
			return nil, fmt.Errorf("invalid generated content")
		}
		if _, err = c.Send(response.Chain()); err != nil {
			return nil, err
		}
		result, err := modelservicecaller.RunModel(c, agentapi.RunRequest{Input: llm.Request{Messages: []llm.Message{llm.User(input)}}, Tools: &agentapi.ToolSelection{}})
		if err != nil {
			return nil, err
		}
		if len(result.Steps) != 1 || len(result.Content) != 2 || result.Content[0].Media == nil || !ai.Equal(result.Steps[0].Model.Content, result.Content) {
			return nil, fmt.Errorf("invalid run steps")
		}
		handle, err := modelservicecaller.Run(c, turn.Request{Input: input})
		if err != nil {
			return nil, err
		}
		completed, err := handle.Result(c)
		if err != nil {
			return nil, err
		}
		if len(completed.Run.Content) != 2 || completed.Run.Content[0].Media == nil || len(completed.Deliveries) < 2 {
			return nil, fmt.Errorf("missing turn media or receipts")
		}
		return result.Chain(), nil
	})
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"gemini-generate-content","base_url":%q}}],"models":[{"name":"chat","model":"fixture","provider":"scripted","type":"chat","input_modalities":["image"],"max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
	h := plugintest.New(t).Plugin(p).Plugin(caller).Config(p, config).Admin("owner").AllowedInstances(p).Start()
	reply := h.Text(plugintest.Private("owner"), plugintest.User{ID: "owner"}, "/ordered")
	for _, o := range reply.Outcomes {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	if len(reply.Sends) < 2 {
		t.Fatalf("received %d sends", len(reply.Sends))
	}
}
