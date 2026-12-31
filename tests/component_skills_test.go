package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/skillcaller"
)

// TestComponentSkillScope 在真实 Session 内核对来源隔离、平台筛选、相对路径与组件开关。
func TestComponentSkillScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	plugin := skillcaller.New()
	p := agent.New()
	calls := []string{`{"name":"hidden"}`, `{"name":"hidden","path":"scripts/run.sh","run":true}`, `{"name":"recap-3"}`, `{"name":"recap-3","path":"guide.txt"}`, `{"name":"recap-3","path":"scripts/run.sh","run":true}`}
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var system string
		var results []string
		for _, m := range req.Messages {
			if m.Role == "system" {
				system += m.Content
			}
			if m.Role == "tool" {
				results = append(results, m.Content)
			}
		}
		if strings.Contains(system, "hidden guide") || strings.Contains(system, "alonabot-plugin-guides:recap") || !strings.Contains(system, "| `recap-3` | 组件指南") || !strings.Contains(system, "| `recap-2` | Native") {
			t.Errorf("unexpected directory: %s", system)
			answer(w, "failed")
			return
		}
		if len(results) < len(calls) {
			i := len(results)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"step%d","type":"function","function":{"name":"load_skill","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", i, calls[i])
			return
		}
		for i, want := range []string{"unknown skill", "unknown skill", "Read guide.txt", "report-ok", "report-ok"} {
			if !strings.Contains(results[i], want) {
				t.Errorf("step %d: %s", i, results[i])
			}
		}
		answer(w, "done")
	})
	t.Cleanup(upstream.Close)
	h := testCore{t, plugintest.New(t).Plugin(p).Plugin(plugin).Config(p, chatConfig(upstream.URL)).AllowedInstances(p).Start()}
	for _, name := range []string{"recap", "recap-2"} {
		h.manage(http.MethodPost, pageAPI+"skills", map[string]string{"name": name, "body": "Native"})
	}
	h.group("test", "member").say("/ask recap").RequireReply(t, "done")
	h.manage(http.MethodPut, pageAPI+"skills/enabled", map[string]any{"name": "alonabot-plugin-guides:recap", "enabled": false})
	var page struct {
		Skills []struct {
			Key     string
			Enabled bool
		}
	}
	if err := json.Unmarshal(h.manage(http.MethodGet, pageAPI+"skills", nil), &page); err != nil {
		t.Fatal(err)
	}
	states := map[string]bool{}
	for _, skill := range page.Skills {
		states[skill.Key] = skill.Enabled
	}
	if enabled, found := states["alonabot-plugin-guides:recap"]; !found || enabled || !states["recap"] || !states["recap-2"] {
		t.Fatalf("unexpected skills: %+v", page.Skills)
	}
}
