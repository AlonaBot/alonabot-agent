package agent_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestProfileAgentSwitch 验证管理页和聊天命令共用开关、自定义覆盖与管理员恢复权限。
func TestProfileAgentSwitch(t *testing.T) {
	// 1. 两个群共用自定义配置，第三个群沿用默认配置。
	p := agent.New()
	h := plugintest.New(t).Plugin(p).Config(p, `{"triggers": [], "wake_words": ["hello"]}`).Admin("owner").AllowedInstances(p).Start()
	owner, member := plugintest.User{ID: "owner"}, plugintest.User{ID: "member"}
	a, b, c := plugintest.Group("a"), plugintest.Group("b"), plugintest.Group("c")
	var custom struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(manage(t, h, http.MethodPost, "/api/v1/profiles", map[string]any{"name": "Work", "color": "teal"}), &custom); err != nil {
		t.Fatal(err)
	}
	plugins := "/api/v1/profiles/" + custom.ID + "/plugins"
	path := plugins + "/alonabot-agent-official"
	manage(t, h, http.MethodPatch, path, map[string]any{"overrides": map[string]any{"triggers": []string{"mention"}, "wake_words": []string{"ping"}}})
	for _, chat := range []plugintest.Chat{a, b} {
		h.Text(chat, owner, "/profile Work").RequireReply(t, "Switched to the “Work” profile.")
	}
	h.Text(c, owner, "/profile").RequireReply(t, "The current profile is “默认”.")

	// 2. 一个群关闭后，只有管理员可恢复，另一个配置文件继续工作。
	before := string(manage(t, h, http.MethodGet, plugins, nil))
	off := h.Text(a, owner, "/agent off")
	// 模块依赖的 Core v0.7.0 尚未提供独立开关，提示升级且不得回写触发方式。
	if len(off.Sends) == 1 && off.Sends[0].Text() == "Update Core to turn the Agent on or off for this profile." {
		if after := string(manage(t, h, http.MethodGet, plugins, nil)); before != after {
			t.Fatalf("unsupported switch changed settings: %s", after)
		}
		return
	}
	off.RequireReply(t, "Disabled the Agent for “Work” (chats: 2).")
	for _, chat := range []plugintest.Chat{a, b} {
		if r := h.Message(chat, member, message.Chain{message.Mention("bot"), message.Text("hi")}); len(r.Sends) != 0 || len(r.Outcomes) != 0 {
			t.Fatalf("disabled mention: %+v", r)
		}
		for _, text := range []string{"/ask hello", "/profile", "/agent on", "ping"} {
			if r := h.Text(chat, member, text); len(r.Sends) != 0 || len(r.Outcomes) != 0 {
				t.Fatalf("disabled %s: %+v", text, r)
			}
		}
	}
	const active = "No chat model is enabled right now."
	h.Text(c, member, "/ask hi").RequireReply(t, active)
	h.Text(b, owner, "/agent on").RequireReply(t, "Enabled the Agent for “Work” (chats: 2).")
	if after := string(manage(t, h, http.MethodGet, plugins, nil)); before != after {
		t.Fatalf("before %s after %s", before, after)
	}
	h.Text(a, member, "/ask hi").RequireReply(t, active)

	// 3. 管理页与命令使用相同开关，默认配置文件也可独立停用。
	manage(t, h, http.MethodPatch, path, map[string]any{"enabled": false})
	if r := h.Text(b, owner, "/ask hi"); len(r.Sends) != 0 {
		t.Fatal(r.Sends)
	}
	h.Text(a, owner, "/agent on").RequireReply(t, "Enabled the Agent for “Work” (chats: 2).")
	h.Text(c, owner, "/agent off").RequireReply(t, "Disabled the Agent for “默认” (chats: 1).")
	h.Text(b, member, "/ask hi").RequireReply(t, active)
	h.Text(c, owner, "/agent on").RequireReply(t, "Enabled the Agent for “默认” (chats: 1).")
	h.Text(c, member, "/ask hi").RequireReply(t, active)
}
