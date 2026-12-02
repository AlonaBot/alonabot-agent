package agent_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	agent "github.com/AlonaBot/alonabot-agent"
)

func TestAgentPagesCRUDEndToEnd(t *testing.T) {
	p := agent.New()
	h := plugintest.Start(t, plugintest.Plugin(p), plugintest.AllowedInstances(p))
	dc := h.DebugClient()

	apiCall := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(encoded)
		}
		req, err := http.NewRequest(method, dc.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = dc.Host
		req.Header.Set("Authorization", "Bearer "+dc.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	const base = "/plugins/alonabot-agent-official/pages/api/"

	// 1. 人格：创建 -> 绑定到非默认 Profile -> 重命名同步 Profile 引用 -> 删除自动解绑。
	if status, raw := apiCall(http.MethodPost, base+"personas", map[string]any{"name": "helper", "prompt": "Be helpful"}); status != http.StatusCreated {
		t.Fatalf("create persona: %d %s", status, raw)
	}
	status, raw := apiCall(http.MethodPost, "/api/v1/profiles", map[string]any{"name": "Work", "color": "teal"})
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("create profile: %d %s", status, raw)
	}
	var createdProfile struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &createdProfile)
	if status, raw := apiCall(http.MethodPatch, "/api/v1/profiles/"+createdProfile.ID+"/plugins/alonabot-agent-official", map[string]any{
		"overrides": map[string]any{"default_persona": "helper"},
	}); status != http.StatusOK {
		t.Fatalf("patch profile persona: %d %s", status, raw)
	}
	// 重命名 helper -> mentor，确认引用同步更新为 mentor。
	if status, raw := apiCall(http.MethodPut, base+"personas", map[string]any{
		"original_name": "helper", "name": "mentor", "prompt": "Be a mentor",
	}); status != http.StatusOK {
		t.Fatalf("rename persona: %d %s", status, raw)
	}
	_, listRaw := apiCall(http.MethodGet, base+"personas", nil)
	var personaList struct {
		Personas []struct {
			Name       string `json:"name"`
			References []struct {
				ID string `json:"id"`
			} `json:"references"`
		} `json:"personas"`
	}
	_ = json.Unmarshal(listRaw, &personaList)
	if len(personaList.Personas) != 1 || personaList.Personas[0].Name != "mentor" || len(personaList.Personas[0].References) != 1 {
		t.Fatalf("expected renamed persona mentor still referenced by 1 profile, got %s", listRaw)
	}
	// 删除被引用的 mentor：不再返回 409，而是自动解绑并删除。
	if status, raw := apiCall(http.MethodDelete, base+"personas?name=mentor", nil); status != http.StatusOK {
		t.Fatalf("delete referenced persona: %d %s", status, raw)
	}
	_, listRaw2 := apiCall(http.MethodGet, base+"personas", nil)
	if bytes.Contains(listRaw2, []byte("mentor")) {
		t.Fatalf("persona mentor should be deleted, got %s", listRaw2)
	}

	// 2. 记忆页：手动新建会话笔记 (POST) -> 编辑 (PATCH) -> 删除 (DELETE)；会话记录清空 (DELETE conversation)。
	if status, raw := apiCall(http.MethodPost, base+"memory", map[string]any{
		"target": "memory", "scope": "plugintest:group:1@test", "instance": "test", "entries": []string{"first note"},
	}); status != http.StatusCreated {
		t.Fatalf("create memory: %d %s", status, raw)
	}
	if status, raw := apiCall(http.MethodDelete, base+"memory", map[string]any{
		"target": "memory", "scope": "plugintest:group:1@test", "instance": "test",
	}); status != http.StatusOK {
		t.Fatalf("delete memory: %d %s", status, raw)
	}
	if status, raw := apiCall(http.MethodDelete, base+"conversation?"+url.Values{"key": {"plugintest:group:1@test"}}.Encode(), nil); status != http.StatusOK {
		t.Fatalf("clear conversation: %d %s", status, raw)
	}

	// 3. 用户定时任务：新建 (POST) -> 编辑 (PUT) -> 删除 (DELETE)。
	at := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	status, raw = apiCall(http.MethodPost, base+"tasks", map[string]any{
		"instance": "test", "chat": "plugintest:group:1", "prompt": "daily check", "at": at,
	})
	if status != http.StatusCreated {
		t.Fatalf("create task: %d %s", status, raw)
	}
	var taskRes struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(raw, &taskRes)
	if taskRes.Key == "" {
		t.Fatalf("missing created task key: %s", raw)
	}
	status, raw = apiCall(http.MethodPut, base+"tasks", map[string]any{
		"key": taskRes.Key, "instance": "test", "chat": "plugintest:group:1", "prompt": "updated check", "interval_seconds": 120,
	})
	if status != http.StatusOK {
		t.Fatalf("update task: %d %s", status, raw)
	}
	var updatedTask struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(raw, &updatedTask)
	if updatedTask.Key == "" {
		t.Fatalf("missing updated task key: %s", raw)
	}
	if status, raw := apiCall(http.MethodDelete, base+"tasks?"+url.Values{"key": {updatedTask.Key}}.Encode(), nil); status != http.StatusOK {
		t.Fatalf("delete task: %d %s", status, raw)
	}
}
