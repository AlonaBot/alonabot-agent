package agent_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestCommandMarkdownFormatting 验证命令的 Markdown 排版、无 Markdown 降级及 /new 提示的权限与配置筛选。
func TestCommandMarkdownFormatting(t *testing.T) {
	p := agent.New()
	configuration, err := json.Marshal(map[string]any{
		"providers": []any{
			map[string]any{
				"custom": map[string]any{
					"name":     "local",
					"protocol": "openai-compatible",
					"base_url": "http://127.0.0.1:1/v1",
					"api_keys": []any{map[string]any{"key": "test"}},
				},
			},
		},
		"models": []any{
			map[string]any{
				"name":              "chat-a",
				"provider":          "local",
				"model":             "chat-a",
				"type":              "chat",
				"max_output_tokens": 1024,
			},
			map[string]any{
				"name":              "chat-b",
				"provider":          "local",
				"model":             "chat-b",
				"type":              "chat",
				"max_output_tokens": 1024,
			},
		},
		"chat_model":        "chat-a",
		"usage_enabled":     false,
		"advanced_controls": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t).
		Plugin(p).
		Config(p, string(configuration)).
		Admin("owner").
		Capabilities("message.send", "message.markdown").
		Start()

	owner := plugintest.User{ID: "owner"}
	member := plugintest.User{ID: "member"}

	// 1. /provider 列出结构化 Markdown 列表并标记当前模型。
	modelsRes := h.Text(plugintest.Private(owner.ID), owner, "/provider")
	if len(modelsRes.Sends) != 1 || modelsRes.Sends[0].Err != nil {
		t.Fatalf("/provider sends = %+v", modelsRes.Sends)
	}
	wantModels := "### Available Chat Models\n\n- chat-a (current)\n- chat-b"
	if got := modelsRes.Sends[0].Text(); got != wantModels {
		t.Fatalf("/provider reply =\n%s\nwant:\n%s", got, wantModels)
	}
	seg, ok := modelsRes.Sends[0].Chain[0].(message.TextSegment)
	if !ok || len(seg.Entities) < 2 {
		t.Fatalf("/provider expected rich entities, got %+v", modelsRes.Sends[0].Chain[0])
	}

	// 2. /profile 未知名称返回带可用列表的 Markdown。
	unknownProfile := h.Text(plugintest.Private(owner.ID), owner, "/profile nope")
	if len(unknownProfile.Sends) != 1 || unknownProfile.Sends[0].Err != nil {
		t.Fatalf("/profile nope sends = %+v", unknownProfile.Sends)
	}
	if got := unknownProfile.Sends[0].Text(); !strings.Contains(got, "Unknown profile: nope.") || !strings.Contains(got, "### Available Profiles") {
		t.Fatalf("/profile nope reply = %q", got)
	}

	// 3. 普通用户多次执行 /new 时，始终附带随机提示，且绝不泄露管理员命令或已关闭功能提示。
	forbiddenForMember := []string{"/persona", "/provider", "/profile", "/agent on", "/usage", "/think", "/compact", "/busy"}
	for range 30 {
		res := h.Text(plugintest.Private(member.ID), member, "/new")
		if len(res.Sends) != 1 || res.Sends[0].Err != nil {
			t.Fatalf("member /new sends = %+v", res.Sends)
		}
		got := res.Sends[0].Text()
		if !strings.HasPrefix(got, "Conversation cleared.\n\n> Tip: ") {
			t.Fatalf("member /new reply = %q, want reset + tip", got)
		}
		for _, forbidden := range forbiddenForMember {
			if strings.Contains(got, forbidden) {
				t.Fatalf("member /new leaked unavailable command %q in %q", forbidden, got)
			}
		}
	}

	// 4. 管理员执行 /new 同样带富文本实体（Bold + Code），且可以抽中管理员提示。
	sawAdminTip := false
	for range 60 {
		res := h.Text(plugintest.Private(owner.ID), owner, "/new")
		if len(res.Sends) != 1 || res.Sends[0].Err != nil {
			t.Fatalf("owner /new sends = %+v", res.Sends)
		}
		got := res.Sends[0].Text()
		if !strings.HasPrefix(got, "Conversation cleared.\n\n> Tip: ") {
			t.Fatalf("owner /new reply = %q, want reset + tip", got)
		}
		if strings.Contains(got, "/persona") || strings.Contains(got, "/provider") || strings.Contains(got, "/profile") || strings.Contains(got, "/agent on") {
			sawAdminTip = true
			break
		}
	}
	if !sawAdminTip {
		t.Fatal("expected admin /new to include admin tips")
	}

	// 5. 无 message.markdown 能力时同样可正常回复并降级为纯文本。
	plainPlugin := agent.New()
	plainHarness := plugintest.New(t).
		Plugin(plainPlugin).
		Config(plainPlugin, string(configuration)).
		Admin("owner").
		Capabilities("message.send").
		Start()
	plainRes := plainHarness.Text(plugintest.Private(member.ID), member, "/new")
	last := plainRes.Sends[len(plainRes.Sends)-1]
	if last.Err != nil {
		t.Fatalf("plain /new failed: %v", last.Err)
	}
	if !strings.HasPrefix(last.Text(), "Conversation cleared.\n\n> Tip: ") {
		t.Fatalf("plain /new reply = %q", last.Text())
	}
}
