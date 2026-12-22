package agent_test

import (
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestIdleCommands 经 Core 派发验证缺失默认人格时仍可启动并回复空闲命令。
func TestIdleCommands(t *testing.T) {
	p := agent.New()
	h := plugintest.New(t).Plugin(p).Config(p, `{"default_persona":"missing"}`).AllowedInstances(p).Capabilities("message.send").Start()
	for _, command := range []string{"/status", "/stop", "/queue", "/busy"} {
		result := h.Text(plugintest.Group("idle"), plugintest.User{ID: "member"}, command)
		if len(result.Sends) != 1 || result.Sends[0].Text() != "You have no running or queued tasks in this chat." {
			t.Errorf("%s: sends=%+v outcomes=%+v", command, result.Sends, result.Outcomes)
		}
	}
}
