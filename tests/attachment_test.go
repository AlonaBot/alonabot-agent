package agent_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestLocalAttachments 验证管理员附件的本地路径、ViewImage 读取本地图片，以及普通成员与重置边界。
func TestLocalAttachments(t *testing.T) {
	// 1. 脚本化模型在首次请求时用附件路径调用 ViewImage，其余请求直接结束。
	var input string
	var viewed, pathSchema bool
	paths := regexp.MustCompile(` path=("(?:[^"\\]|\\.)*")`)
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name       string          `json:"name"`
					Parameters json.RawMessage `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		pathSchema = false
		for _, tool := range request.Tools {
			pathSchema = pathSchema || tool.Function.Name == "ViewImage" && strings.Contains(string(tool.Function.Parameters), `"path"`)
		}
		called := false
		for _, entry := range request.Messages {
			if entry.Role == "tool" {
				called = true
				viewed = !strings.Contains(string(entry.Content), "error")
			}
		}
		delta, reason := `{"content":"done"}`, "stop"
		if !called {
			input = messageText(t, request.Messages[len(request.Messages)-1].Content)
			if found := paths.FindAllStringSubmatch(input, -1); len(found) == 2 {
				arguments, _ := json.Marshal(`{"path":` + found[1][1] + `}`)
				delta, reason = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"view","type":"function","function":{"name":"ViewImage","arguments":%s}}]}`, arguments), "tool_calls"
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", delta, reason); err != nil {
			t.Error(err)
		}
	})
	defer upstream.Close()
	p := agent.New()
	configuration, _ := json.Marshal(map[string]any{
		"providers":  []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
		"models":     []any{map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024, "image_input": true}},
		"chat_model": "chat",
	})
	h := plugintest.New(t).Plugin(p).Config(p, string(configuration)).Admin("owner").AllowedInstances(p).Start()
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	chain := func() message.Chain {
		return message.Chain{
			message.Text("/ask read these"),
			message.File(h.Fixture(plugintest.InstanceID, "report", plugintest.Media{Data: []byte("quarterly numbers"), MIME: "text/plain", Filename: "报告 $(id).txt"}), "报告 $(id).txt"),
			message.Image(h.Fixture(plugintest.InstanceID, "picture", plugintest.Media{Data: picture.Bytes(), MIME: "image/png", Filename: "picture.png"})),
		}
	}
	chat, owner := plugintest.Group("files"), plugintest.User{ID: "owner"}

	// 2. 管理员附件写入磁盘，路径只保留扩展名，模型可按路径查看图片。
	h.Message(chat, owner, chain()).RequireReply(t, "done")
	found := paths.FindAllStringSubmatch(input, -1)
	if len(found) != 2 || !viewed || !pathSchema {
		t.Fatalf("input = %s, viewed = %t, path schema = %t", input, viewed, pathSchema)
	}
	report, err := strconv.Unquote(found[0][1])
	if err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(report); err != nil || string(content) != "quarterly numbers" || filepath.Base(report) != "file.txt" {
		t.Fatalf("saved %s = %q, %v", report, content, err)
	}

	// 3. 普通成员不产生本地文件，也不能指定主机路径。
	h.Message(plugintest.Group("members"), plugintest.User{ID: "member"}, chain()).RequireReply(t, "done")
	if strings.Contains(input, " path=") || pathSchema {
		t.Fatalf("member input = %s, path schema = %t", input, pathSchema)
	}

	// 4. 清空会话后删除附件。
	h.Text(chat, owner, "/new")
	if _, err := os.Stat(report); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("attachment remains after reset: %v", err)
	}
}

// messageText 合并文本或多段内容中的正文。
func messageText(t *testing.T, content json.RawMessage) string {
	t.Helper()
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &parts); err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		text += part.Text
	}
	return text
}
