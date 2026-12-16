package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/internal/modelservicecaller"
)

// TestAgentContext 经真实 Core、调用方插件与 Provider 验证会话上下文快照、读取范围与插件准入。
func TestAgentContext(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": "hello"}}}})
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	// configuration 生成关闭内置记忆的单聊天模型配置，extra 覆盖准入等全局字段。
	configuration := func(extra map[string]any) string {
		values := map[string]any{
			"providers":            []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
			"models":               []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat-id", "type": "chat", "max_output_tokens": 1024}},
			"chat_model":           "chat",
			"memory_enabled":       false,
			"hook_allowed_plugins": []any{"*"},
		}
		for key, value := range extra {
			values[key] = value
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}

	// start 用同一份 Provider 与配置启动一套真实 Core，并登记调用方插件。
	start := func(t *testing.T, caller *sdk.Plugin, extra map[string]any) *plugintest.Harness {
		agentPlugin := agent.New()
		return plugintest.New(t).Plugin(agentPlugin).Plugin(caller).Config(agentPlugin, configuration(extra)).Admin("owner").AllowedInstances(agentPlugin).Start()
	}

	// 1. 准入插件读到的人格、近期对话和模型与其下一轮模型输入一致。
	t.Run("allowed", func(t *testing.T) {
		caller := modelservicecaller.New()
		caller.Command("contextsnapshot").Handle(func(c *sdk.CommandContext) (message.Content, error) {
			snapshot, err := modelservicecaller.Context(c, agentapi.ContextRequest{})
			if err != nil {
				return nil, err
			}
			if snapshot.PersonaPrompt == "" || snapshot.ConfiguredModel != "chat" || snapshot.LastUsedModel != "chat" || snapshot.ReasoningEffort != "" || snapshot.Summary != "" {
				return nil, fmt.Errorf("unexpected context: %+v", snapshot)
			}
			if len(snapshot.RecentMessages) != 2 {
				return nil, fmt.Errorf("recent messages = %+v", snapshot.RecentMessages)
			}
			asked, answered := snapshot.RecentMessages[0], snapshot.RecentMessages[1]
			if asked.Role != llm.RoleUser || !strings.HasSuffix(asked.Text, "hello") || answered.Role != llm.RoleAssistant || answered.Text != "hello" {
				return nil, fmt.Errorf("recent messages = %+v", snapshot.RecentMessages)
			}
			return message.Text("context passed"), nil
		})
		h := start(t, caller, nil)
		user := plugintest.User{ID: "owner"}
		turn := h.Text(plugintest.Private(user.ID), user, "/ask hello")
		for _, outcome := range turn.Outcomes {
			if outcome.Err != nil {
				t.Fatalf("conversation failed: %v", outcome.Err)
			}
		}
		h.Text(plugintest.Private(user.ID), user, "/contextsnapshot").RequireReply(t, "context passed")
	})

	// 2. 其他会话的群聊 SID 只读归档窗口，摘要与近期对话保持为空。
	t.Run("foreign group session", func(t *testing.T) {
		caller := modelservicecaller.New()
		caller.Command("contextforeign").Handle(func(c *sdk.CommandContext) (message.Content, error) {
			snapshot, err := modelservicecaller.Context(c, agentapi.ContextRequest{Session: message.SID(c.Instance(), message.ChatGroup, "elsewhere", "")})
			if err != nil {
				return nil, err
			}
			if snapshot.Summary != "" || len(snapshot.RecentMessages) != 0 {
				return nil, fmt.Errorf("external session context: %+v", snapshot)
			}
			return message.Text("external context passed"), nil
		})
		h := start(t, caller, nil)
		user := plugintest.User{ID: "owner"}
		h.Text(plugintest.Group("g1"), user, "/ask hello")
		h.Text(plugintest.Group("g1"), user, "/contextforeign").RequireReply(t, "external context passed")
	})

	// 3. 其他会话的私聊 SID 不被支持。
	t.Run("foreign private session", func(t *testing.T) {
		caller := modelservicecaller.New()
		caller.Command("contextprivate").Handle(func(c *sdk.CommandContext) (message.Content, error) {
			if _, err := modelservicecaller.Context(c, agentapi.ContextRequest{Session: message.SID(c.Instance(), message.ChatPrivate, "someone", "")}); errcode.Of(err) != errcode.Unsupported {
				return nil, fmt.Errorf("context error = %v, want Unsupported", err)
			}
			return message.Text("private context refused"), nil
		})
		h := start(t, caller, nil)
		user := plugintest.User{ID: "owner"}
		h.Text(plugintest.Private(user.ID), user, "/contextprivate").RequireReply(t, "private context refused")
	})

	// 4. hook_allowed_plugins 未列出的插件读取返回 PermissionDenied。
	t.Run("denied", func(t *testing.T) {
		caller := modelservicecaller.New()
		caller.Command("contextdenied").Handle(func(c *sdk.CommandContext) (message.Content, error) {
			if _, err := modelservicecaller.Context(c, agentapi.ContextRequest{}); errcode.Of(err) != errcode.PermissionDenied {
				return nil, fmt.Errorf("context error = %v, want PermissionDenied", err)
			}
			return message.Text("context denied"), nil
		})
		h := start(t, caller, map[string]any{"hook_allowed_plugins": []any{"another-plugin"}})
		user := plugintest.User{ID: "owner"}
		h.Text(plugintest.Private(user.ID), user, "/contextdenied").RequireReply(t, "context denied")
	})
}
