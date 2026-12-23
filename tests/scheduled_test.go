package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
)

// TestScheduledReminderTime 验证模型收到 Core 的计划时间和 Agent 的实际执行时间。
func TestScheduledReminderTime(t *testing.T) {
	// TriggerTask 以 Core 测试时钟作为计划时间，Agent 仍使用主机时钟。
	planned := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		input := request.Messages[len(request.Messages)-1].Content
		_, times, found := strings.Cut(input, " time=")
		actual, rest, _ := strings.Cut(times, " scheduled_at=")
		run, err := time.Parse(time.RFC3339, actual)
		if !found || err != nil || !run.After(planned) || !strings.HasPrefix(rest, planned.Local().Format(time.RFC3339)+"]\nremind me") {
			t.Errorf("scheduled input = %q", input)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	p := agent.New()
	p.Command("remind").Handle(func(c *sdk.CommandContext) error {
		_, err := tasks.AgentTask.At(c, time.Now().Add(time.Hour), tasks.ScheduledPrompt{Target: messaging.Target{SID: c.Session()}, Prompt: "remind me"}, taskapi.Key("reminder"))
		return err
	})
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
	h := plugintest.New(t).WithClock(plugintest.NewClock(planned)).Plugin(p).Config(p, config).AllowedInstances(p, plugintest.InstanceID).Capabilities("message.send").Start()
	h.Text(plugintest.Group("scheduled"), plugintest.User{ID: "owner"}, "/remind")
	h.TriggerTask(p, "agent", "reminder").RequireReply(t, "done")
}
