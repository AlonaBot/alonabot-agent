package agent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// importSkills 通过技能页导入本机目录。
func importSkills(h management, paths ...string) {
	h.manage(http.MethodPost, pageAPI+"skills/import", map[string]any{"paths": paths})
}

// TestSkillFilesScriptsAndProfiles 验证普通用户能读取附属文件、执行脚本，且配置文件与技能页的停用设置都会收走技能。
func TestSkillFilesScriptsAndProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	t.Setenv("ALONABOT_SESSION_SECRET", "test-secret")
	skillDir := t.TempDir()
	for name, content := range map[string]string{
		"private.txt":               "outside-marker",
		"beta/.env":                 "outside-marker",
		"beta/logo.png":             "\x89PNG\x00",
		"alpha/SKILL.md":            "---\nname: alpha\ndescription: Alpha skill.\n---\nAlpha body.",
		"beta/SKILL.md":             "---\nname: beta\ndescription: Beta skill.\n---\nRead guides/deep/usage.md.",
		"beta/guides/deep/usage.md": "Usage text.",
		"beta/scripts/report.sh": `pwd -P
printf 'report:%s|%s|%s|[%s]' "$1" "$2" "$3" "$ALONABOT_SESSION_SECRET"
exit 3`,
	} {
		path := filepath.Join(skillDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Symlink(filepath.Join(skillDir, "private.txt"), filepath.Join(skillDir, "beta", "leak.txt")); err != nil {
		t.Fatal(err)
	}

	// 1. 上游依次请求正文、附属文件和脚本，结果原样回到下一次请求；没有技能工具时直接结束。
	calls := []struct{ id, arguments, want string }{
		{"list", `{}`, "| `beta` | Beta skill."},
		{"instructions", `{"name":"beta"}`, "Read guides/deep/usage.md."},
		{"guide", `{"name":"beta","path":"./guides/deep/usage.md"}`, "Usage text."},
		{"script", `{"name":"beta","path":"scripts/report.sh","run":true,"args":["a b","$(id)",";"]}`, "report:a b|$(id)|;|[]"},
		{"disabled", `{"name":"alpha"}`, "unknown skill"},
		{"parent", `{"name":"beta","path":"../private.txt"}`, "error:"},
		{"link", `{"name":"beta","path":"leak.txt"}`, "error:"},
		{"run-parent", `{"name":"beta","path":"../private.txt","run":true}`, "error:"},
		{"run-link", `{"name":"beta","path":"leak.txt","run":true}`, "error:"},
		{"run-markdown", `{"name":"beta","path":"guides/deep/usage.md","run":true}`, "error:"},
	}
	type observation struct {
		system   string
		hasSkill bool
		results  map[string]string
	}
	var latest atomic.Pointer[observation]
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
				ID      string `json:"tool_call_id"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		seen := &observation{results: map[string]string{}}
		for _, tool := range request.Tools {
			seen.hasSkill = seen.hasSkill || tool.Function.Name == "load_skill"
		}
		for _, m := range request.Messages {
			switch m.Role {
			case "system":
				seen.system += m.Content
			case "user":
				if !strings.HasPrefix(m.Content, currentTimePrefix) {
					clear(seen.results)
				}
			case "tool":
				seen.results[m.ID] = m.Content
			}
		}
		latest.Store(seen)
		if strings.Contains(seen.system, "| `beta` | Beta skill.") && seen.hasSkill && len(seen.results) < len(calls) {
			call := calls[len(seen.results)]
			name := "load_skill"
			if call.id == "list" {
				name = "list_skill"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", call.id, name, call.arguments)
			return
		}
		answer(w, "done")
	})
	t.Cleanup(upstream.Close)

	config := strings.TrimSuffix(chatConfig(upstream.URL), "}") + `,"skills":{"alpha":false,"alonabot-agent-official:message-composition":false,"alonabot-agent-official:tool-discovery":false,"alonabot-agent-official:skill-install":false,"alonabot-agent-official:skill-creator":false}}`
	h := startAgent(t, config)
	chat := h.group("skills", "member")
	call := h.manage
	importSkills(h, filepath.Join(skillDir, "alpha"), filepath.Join(skillDir, "beta"))
	requireSkillResources(t, h, skillDir)

	// 2. 默认配置文件停用 alpha，普通成员仍能完整使用 beta。
	chat.say("/ask use the skill").RequireReply(t, "done")
	seen := latest.Load()
	if strings.Contains(seen.system, "| `alpha` | ") || !strings.Contains(seen.system, "| `beta` | Beta skill.") {
		t.Fatalf("system prompt = %s", seen.system)
	}
	if strings.Contains(seen.results["list"], "| `alpha` |") {
		t.Fatal("disabled skill listed")
	}
	for _, call := range calls {
		if result := seen.results[call.id]; !strings.Contains(result, call.want) || strings.Contains(result, "outside-marker") {
			t.Errorf("%s result=%q", call.id, result)
		}
	}
	var script struct {
		Stdout   string
		ExitCode int `json:"exit_code"`
	}
	realDir, err := filepath.EvalSymlinks(filepath.Join(skillDir, "beta"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(seen.results["script"]), &script); err != nil || script.ExitCode != 3 || script.Stdout != realDir+"\nreport:a b|$(id)|;|[]" {
		t.Fatalf("script=%+v err=%v", script, err)
	}
	instructions := seen.results["instructions"]
	if !strings.Contains(instructions, "guides/deep/usage.md") || !strings.Contains(instructions, "scripts/report.sh") || strings.Contains(instructions, skillDir) || strings.Contains(instructions, "leak.txt") {
		t.Fatalf("instructions = %q", instructions)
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
	chat.say("/ask again").RequireReply(t, "done")
	if seen := latest.Load(); seen.hasSkill || strings.Contains(seen.system, "| `beta` | ") {
		t.Fatalf("skills remain available: tool=%t system=%s", seen.hasSkill, seen.system)
	}

	// 4. 配置文件重新启用 alpha 后，技能页的停用仍然优先。
	call(http.MethodPatch, "/api/v1/profiles/"+profile.ID+"/plugins/alonabot-agent-official", map[string]any{"overrides": map[string]any{"skills": map[string]any{"alpha": true, "beta": false}}})
	chat.say("/ask alpha").RequireReply(t, "done")
	if seen := latest.Load(); !seen.hasSkill || !strings.Contains(seen.system, "| `alpha` | Alpha skill.") {
		t.Fatalf("alpha is unavailable: %s", seen.system)
	}
	call(http.MethodPut, pageAPI+"skills/enabled", map[string]any{"name": "alpha", "enabled": false})
	call(http.MethodPost, pageAPI+"skills/reload", nil)
	chat.say("/ask alpha again").RequireReply(t, "done")
	if latest.Load().hasSkill {
		t.Fatal("disabled skill is still available")
	}

	// 5. 删除导入的链接后源目录保持完整。
	call(http.MethodDelete, pageAPI+"skills?dir=beta&name=beta", nil)
	if content, err := os.ReadFile(filepath.Join(skillDir, "beta", "guides", "deep", "usage.md")); err != nil || string(content) != "Usage text." {
		t.Fatalf("source after deletion=%q err=%v", content, err)
	}
}

// TestSkillImportAndReload 从候选目录导入链接，核对批量失败、删除、改名与损坏状态恢复。
func TestSkillImportAndReload(t *testing.T) {
	// 1. 使用隔离的主目录核对同名候选、格式错误与无关目录。
	h, corrupt := startSkillDirectory(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const document = "---\nname: demo\ndescription: Demo.\n---\nBody."
	for path, body := range map[string]string{
		".claude/skills/demo/SKILL.md":  strings.ReplaceAll(document, "\n", "\r\n"),
		".codex/skills/demo/SKILL.md":   document,
		".codex/skills/broken/SKILL.md": "Body.",
		".codex/skills/notes/README.md": "Notes.",
	} {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(home, ".claude", "skills", "demo")
	broken := filepath.Join(home, ".codex", "skills", "broken")
	type candidate struct{ Name, Path, Problem string }
	candidates := func(query string) []candidate {
		var page struct{ Skills []candidate }
		if err := json.Unmarshal(h.manage(http.MethodGet, pageAPI+"skills/import"+query, nil), &page); err != nil {
			t.Fatal(err)
		}
		return page.Skills
	}
	found := candidates("")
	if len(found) != 2 || found[0] != (candidate{Name: "demo", Path: source}) || found[1].Path != broken || found[1].Problem == "" {
		t.Fatalf("candidates=%+v", found)
	}

	// 2. 批量导入含无效目录时没有任何链接，单独导入后原目录从候选中消失。
	requireSkillDirectory(t, h, "", false, false)
	status, raw := h.request(http.MethodPost, pageAPI+"skills/import", map[string]any{"paths": []string{source, broken}})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), broken) {
		t.Fatalf("invalid import: status=%d body=%s", status, raw)
	}
	requireSkillDirectory(t, h, "", false, false)
	importSkills(h, source)
	requireSkillDirectory(t, h, "demo", true, false)
	if remaining := candidates("?dir=~/.claude/skills"); len(remaining) != 0 {
		t.Fatalf("already imported: %+v", remaining)
	}
	h.manage(http.MethodDelete, pageAPI+"skills?name=demo&dir=demo", nil)
	requireSkillDirectory(t, h, "", false, false)
	if _, err := os.Stat(filepath.Join(source, "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	// 3. 停用状态随技能改名，在文件损坏后保留并报告问题。
	importSkills(h, source)
	h.manage(http.MethodPut, pageAPI+"skills/enabled", map[string]any{"name": "demo", "enabled": false})
	h.manage(http.MethodPut, pageAPI+"skills/file", map[string]string{"name": "demo", "path": "SKILL.md", "content": strings.Replace(document, "demo", "renamed", 1)})
	h.manage(http.MethodPost, pageAPI+"skills/reload", nil)
	requireSkillDirectory(t, h, "renamed", false, false)
	corrupt()
	h.manage(http.MethodPost, pageAPI+"skills/reload", nil)
	requireSkillDirectory(t, h, "renamed", false, true)
}

// requireSkillDirectory 核对单技能场景的目录和停用文件诊断，空名称表示目录应为空。
func requireSkillDirectory(t *testing.T, h management, name string, enabled, damaged bool) {
	t.Helper()
	var page struct {
		Skills []struct {
			Name, Source string
			Enabled      bool
		}
		Problems []struct{ Path, Message string }
	}
	if err := json.Unmarshal(h.manage(http.MethodGet, pageAPI+"skills", nil), &page); err != nil {
		t.Fatal(err)
	}
	page.Skills = slices.DeleteFunc(page.Skills, func(item struct {
		Name, Source string
		Enabled      bool
	}) bool {
		return item.Source != ""
	})
	if name == "" {
		if len(page.Skills) != 0 {
			t.Fatalf("unexpected skills=%+v", page.Skills)
		}
	} else if len(page.Skills) != 1 || page.Skills[0].Name != name || page.Skills[0].Enabled != enabled {
		t.Fatalf("skills=%+v want name=%q enabled=%t", page.Skills, name, enabled)
	}
	if damaged {
		if len(page.Problems) != 1 || filepath.Base(page.Problems[0].Path) != "skills.json" || page.Problems[0].Message == "" {
			t.Fatalf("reload problems=%+v", page.Problems)
		}
	} else if len(page.Problems) != 0 {
		t.Fatalf("unexpected problems=%+v", page.Problems)
	}
}

// requireSkillResources 核实管理页标记越界链接，拒绝无权读取的文件，并区分二进制内容。
func requireSkillResources(t *testing.T, h interface {
	management
	request(string, string, any) (int, []byte)
}, root string) {
	t.Helper()
	var listing struct {
		Files []struct {
			Path    string
			Outside bool
		}
	}
	if err := json.Unmarshal(h.manage(http.MethodGet, pageAPI+"skills/files?name=beta", nil), &listing); err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, file := range listing.Files {
		name := file.Path
		if file.Outside {
			name += "!"
		}
		listed = append(listed, name)
	}
	if !slices.Equal(listed, []string{"SKILL.md", "guides/deep/usage.md", "leak.txt!", "logo.png", "scripts/report.sh"}) {
		t.Fatalf("listed resources=%v", listed)
	}

	const file = pageAPI + "skills/file?name=beta&path="
	for _, path := range []string{filepath.Join(root, "private.txt"), "guides/../../beta/SKILL.md", ".env", "guides", "missing.md"} {
		status, body := h.request(http.MethodGet, file+url.QueryEscape(path), nil)
		want := http.StatusBadRequest
		if path == "missing.md" {
			want = http.StatusNotFound
		}
		if status != want || strings.Contains(string(body), "outside-marker") {
			t.Errorf("read %s: status=%d body=%s", path, status, body)
		}
	}
	var picture struct {
		Text    *bool
		Content string
	}
	if err := json.Unmarshal(h.manage(http.MethodGet, file+"logo.png", nil), &picture); err != nil || picture.Text == nil || *picture.Text || picture.Content != "" {
		t.Errorf("binary preview=%+v err=%v", picture, err)
	}
}
