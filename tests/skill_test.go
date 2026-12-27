package agent_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
)

// manage 以管理员身份调用管理接口，返回成功响应的正文。
func manage(t *testing.T, harness *plugintest.Harness, method, path string, body any) []byte {
	t.Helper()
	client := harness.DebugClient()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, client.URL+path, bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = client.Host
	request.Header.Set("Authorization", "Bearer "+client.Token)
	request.Header.Set("X-Alonabot-Page-Component", "alonabot-agent-official")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(response.Body)
	err = errors.Join(err, response.Body.Close())
	if err != nil || response.StatusCode/100 != 2 {
		t.Fatalf("%s %s: status=%d err=%v body=%s", method, path, response.StatusCode, err, raw)
	}
	return raw
}

// importSkills 通过技能页接口把目录链接为可用技能。
func importSkills(t *testing.T, harness *plugintest.Harness, paths ...string) {
	t.Helper()
	manage(t, harness, http.MethodPost, "/plugins/alonabot-agent-official/pages/api/skills/import", map[string]any{"paths": paths})
}

// TestSkillFilesScriptsAndProfiles 验证普通用户能读取附属文件、执行脚本，且配置文件与技能页的停用设置都会收走技能。
func TestSkillFilesScriptsAndProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	skillDir := t.TempDir()
	for name, content := range map[string]string{
		"alpha/SKILL.md":         "---\nname: alpha\ndescription: Alpha skill.\n---\nAlpha body.",
		"beta/SKILL.md":          "---\nname: beta\ndescription: Beta skill.\n---\nRead guides/usage.md.",
		"beta/guides/usage.md":   "Usage text.",
		"beta/scripts/report.sh": "printf 'report:%s' \"$1\"",
	} {
		path := filepath.Join(skillDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 上游依次请求正文、附属文件和脚本，结果原样回到下一次请求；没有技能工具时直接结束。
	calls := []string{`{"name":"beta"}`, `{"name":"beta","path":"guides/usage.md"}`, `{"name":"beta","path":"scripts/report.sh","run":true,"args":["a b"]}`, `{"name":"alpha"}`}
	var system string
	var hasSkill bool
	var results []string
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		system, hasSkill, results = "", false, nil
		for _, tool := range request.Tools {
			hasSkill = hasSkill || tool.Function.Name == "Skill"
		}
		for _, message := range request.Messages {
			switch message.Role {
			case "system":
				system += message.Content
			case "user":
				if !strings.HasPrefix(message.Content, currentTimePrefix) {
					results = nil
				}
			case "tool":
				results = append(results, message.Content)
			}
		}
		delta, reason := `{"content":"done"}`, "stop"
		if hasSkill && len(results) < len(calls) {
			arguments, _ := json.Marshal(calls[len(results)])
			delta, reason = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"Skill","arguments":%s}}]}`, len(results), arguments), "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", delta, reason); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(upstream.Close)

	p := agent.New()
	configuration, _ := json.Marshal(map[string]any{
		"providers":  []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "skill-test"}}}}},
		"models":     []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024}},
		"chat_model": "chat", "skills": map[string]any{"alpha": false},
	})
	harness := plugintest.New(t).Plugin(p).Config(p, string(configuration)).Admin("owner").AllowedInstances(p).Start()
	chat, user := plugintest.Group("skills"), plugintest.User{ID: "member", Name: "小林"}
	call := func(method, path string, body any) []byte {
		t.Helper()
		return manage(t, harness, method, path, body)
	}
	importSkills(t, harness, filepath.Join(skillDir, "alpha"), filepath.Join(skillDir, "beta"))

	// 2. 默认配置文件停用 alpha，普通成员仍能完整使用 beta。
	harness.Text(chat, user, "/ask use the skill").RequireReply(t, "done")
	if strings.Contains(system, "alpha: ") || !strings.Contains(system, "beta: Beta skill.") {
		t.Fatalf("system prompt = %s", system)
	}
	if len(results) != 4 || !strings.Contains(results[0], "Read guides/usage.md.") || !strings.Contains(results[0], "\nguides/usage.md\nscripts/report.sh") || strings.Contains(results[0], skillDir) {
		t.Fatalf("instructions = %q", results)
	}
	if !strings.Contains(results[1], "Usage text.") || !strings.Contains(results[2], "report:a b") || !strings.Contains(results[2], "exit_code") || !strings.Contains(results[3], "unknown skill") {
		t.Fatalf("results = %q", results)
	}

	// 3. 其他配置文件只停用 beta，alpha 逐项跟随默认；两者都不可用时不再提供技能工具。
	var profile struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(call(http.MethodPost, "/api/v1/profiles", map[string]any{"name": "quiet", "color": "teal"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPatch, "/api/v1/profiles/"+profile.ID+"/plugins/alonabot-agent-official", map[string]any{"overrides": map[string]any{"skills": map[string]any{"beta": false}}})
	var directory struct {
		Chats []struct {
			Session string `json:"session"`
		} `json:"chats"`
	}
	if err := json.Unmarshal(call(http.MethodGet, "/api/v1/chats", nil), &directory); err != nil || len(directory.Chats) != 1 {
		t.Fatalf("chats = %+v, %v", directory, err)
	}
	call(http.MethodPut, "/api/v1/profiles/assignments/sessions", map[string]any{"session": directory.Chats[0].Session, "profile": profile.ID})
	harness.Text(chat, user, "/ask again").RequireReply(t, "done")
	if hasSkill || strings.Contains(system, "beta: ") {
		t.Fatalf("skills remain available: tool=%t system=%s", hasSkill, system)
	}

	// 4. 配置文件重新启用 alpha 后，技能页的停用仍然优先。
	call(http.MethodPatch, "/api/v1/profiles/"+profile.ID+"/plugins/alonabot-agent-official", map[string]any{"overrides": map[string]any{"skills": map[string]any{"alpha": true, "beta": false}}})
	harness.Text(chat, user, "/ask alpha").RequireReply(t, "done")
	if !hasSkill || !strings.Contains(system, "alpha: Alpha skill.") {
		t.Fatalf("alpha is unavailable: %s", system)
	}
	call(http.MethodPut, "/plugins/alonabot-agent-official/pages/api/skills/enabled", map[string]any{"name": "alpha", "enabled": false})
	harness.Text(chat, user, "/ask alpha again").RequireReply(t, "done")
	if hasSkill {
		t.Fatal("disabled skill is still available")
	}
}
