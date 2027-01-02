package agent_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// TestOrderedMedia 经 Core 和 Agent 验证图文顺序、流式回执与原聊天的发送授权。
func TestOrderedMedia(t *testing.T) {
	image := encodeGIF(t, false)
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, `{"models":[]}`)
			return
		}
		var body struct {
			Contents []struct {
				Parts []struct {
					Text       string
					InlineData *struct{ Data []byte }
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Contents) == 0 {
			t.Errorf("decode input: %v", err)
			w.WriteHeader(400)
			return
		}
		parts := body.Contents[0].Parts
		if len(parts) > 0 && strings.Contains(parts[0].Text, "[Turn session=") {
			parts = parts[1:]
		}
		for _, part := range parts {
			if strings.Contains(part.Text, "image unavailable") {
				t.Error("attached image marked unavailable")
			}
		}
		if len(parts) < 4 || parts[0].Text != "rewritten" || parts[1].InlineData == nil || !strings.HasSuffix(parts[2].Text, "between") || parts[3].InlineData == nil {
			t.Errorf("unexpected part order: %+v", parts)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/gif\",\"data\":%q}},{\"text\":\"done\"}]},\"finishReason\":\"STOP\"}]}\n\n", base64.StdEncoding.EncodeToString(image))
	})
	t.Cleanup(upstream.Close)
	config := fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"gemini-generate-content","base_url":%q}}],"models":[{"name":"chat","model":"fixture","provider":"scripted","type":"chat","input_modalities":["image"],"max_output_tokens":1024}],"chat_model":"chat"}`, upstream.URL)
	reply := startMediaCaller(t, config, image).private("owner").say("/ordered")
	for _, o := range reply.Outcomes {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	if len(reply.Sends) < 2 {
		t.Fatalf("received %d sends", len(reply.Sends))
	}
}

type mediaMessage struct {
	Role    string
	Content json.RawMessage
	CallID  string `json:"tool_call_id"`
}

type mediaRequest struct {
	Model    string
	Messages []mediaMessage
	Tools    []struct {
		Function struct {
			Name       string
			Parameters json.RawMessage
		}
	}
}

// supportsPath 判断模型本轮是否有权用本地路径查看图片。
func (r mediaRequest) supportsPath() bool {
	for _, tool := range r.Tools {
		if tool.Function.Name == "view_image" && bytes.Contains(tool.Function.Parameters, []byte(`"path"`)) {
			return true
		}
	}
	return false
}

var attachmentMarker = color.RGBA{R: 73, G: 22, B: 119, A: 255}

// markedPNG 生成带特征像素的附件，用来区分直接上传、转发及工具回传的图片。
func markedPNG(t *testing.T) []byte {
	t.Helper()
	var picture bytes.Buffer
	original := image.NewRGBA(image.Rect(0, 0, 3, 2))
	original.SetRGBA(1, 1, attachmentMarker)
	if err := png.Encode(&picture, original); err != nil {
		t.Fatal(err)
	}
	return picture.Bytes()
}

// TestLocalAttachments 核对管理员的原附件、工具回执和随后新增的图片，验证成员权限与重置清理。
func TestLocalAttachments(t *testing.T) {
	// 1. 从首次请求的真实附件路径发起查看，保留模型收到的下一次请求。
	paths := regexp.MustCompile(` path=("(?:[^"\\]|\\.)*")`)
	var mu sync.Mutex
	var captured []mediaRequest
	upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
		var request mediaRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		captured = append(captured, request)
		first := len(captured) == 1
		mu.Unlock()
		if first {
			input := messageText(t, request.Messages[len(request.Messages)-1].Content)
			for line := range strings.SplitSeq(input, "\n") {
				if match := paths.FindStringSubmatch(line); strings.HasPrefix(line, "[image:") && match != nil {
					arguments, _ := json.Marshal(`{"path":` + match[1] + `}`)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"view","type":"function","function":{"name":"view_image","arguments":%s}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", arguments)
					return
				}
			}
		}
		answer(w, "done")
	})
	t.Cleanup(upstream.Close)
	config := strings.Replace(chatConfig(upstream.URL), `"type":"chat"`, `"type":"chat","input_modalities":["image"]`, 1)
	h := startAgent(t, config)
	picture := markedPNG(t)
	chain := func() message.Chain {
		return message.Chain{message.Text("/ask read these"),
			message.File(h.attachment("report.txt", "text/plain", []byte("quarterly numbers")), "报告 $(id).txt"),
			message.Image(h.attachment("picture.png", "image/png", picture))}
	}
	owner := h.group("files", "owner")
	owner.send(chain()).RequireReply(t, "done")
	mu.Lock()
	requests := captured
	mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("expected attachment and ViewImage follow-up, requests=%d", len(requests))
	}
	if !requests[0].supportsPath() {
		t.Fatalf("missing ViewImage path input=%q", mediaText(t, requests[0].Messages))
	}

	// 2. 回执前的原图和回执后新增的工具图片都必须与附件一致。
	follow := requests[1].Messages
	receipt := -1
	for i, m := range follow {
		if m.Role == "tool" && m.CallID == "view" {
			receipt = i
			break
		}
	}
	if receipt < 0 {
		t.Fatal("missing ViewImage receipt for view")
	}
	for phase, messages := range map[string][]mediaMessage{"attachment": follow[:receipt], "ViewImage result": follow[receipt+1:]} {
		images := modelImages(t, messages)
		if len(images) != 1 {
			t.Fatalf("%s: got %d PNG images, want 1", phase, len(images))
		}
		if images[0].Bounds() != image.Rect(0, 0, 3, 2) || color.RGBAModel.Convert(images[0].At(1, 1)) != attachmentMarker {
			t.Fatalf("%s: image differs from attachment", phase)
		}
	}
	input := messageText(t, requests[0].Messages[len(requests[0].Messages)-1].Content)
	found := paths.FindAllStringSubmatch(input, -1)
	if len(found) != 2 {
		t.Fatalf("attachment paths: %s", input)
	}
	report, err := strconv.Unquote(found[0][1])
	if err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(report); err != nil || string(content) != "quarterly numbers" || filepath.Base(report) != "file.txt" {
		t.Fatalf("saved %s = %q, %v", report, content, err)
	}

	// 3. 普通成员的输入和工具定义都不提供本地路径。
	h.group("members", "member").send(chain()).RequireReply(t, "done")
	mu.Lock()
	member := captured[len(captured)-1]
	mu.Unlock()
	for _, m := range member.Messages {
		if bytes.Contains(m.Content, []byte(" path=")) || member.supportsPath() {
			t.Fatalf("member received local path access: %s", m.Content)
		}
	}

	// 4. 重置后报告和图片一并删除。
	owner.say("/new")
	for _, match := range found {
		path, err := strconv.Unquote(match[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("attachment %s remains after reset: %v", path, err)
		}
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
		t.Error(err)
		return ""
	}
	for _, part := range parts {
		text += part.Text
	}
	return text
}

// TestGIFImages 通过真实媒体读取、历史持久化和模型请求验证动图、转述、损坏输入和旧库恢复。
func TestGIFImages(t *testing.T) {
	animated := encodeGIF(t, true)
	for _, test := range []struct {
		name                     string
		content                  []byte
		caption, legacy, invalid bool
	}{
		{name: "animation", content: animated},
		{name: "caption_fallback", content: animated, caption: true},
		{name: "legacy_history", content: animated, legacy: true},
		{name: "corrupt", content: []byte("GIF89a broken"), invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// 1. 捕获视觉模型和转述模型的实际请求。
			var mu sync.Mutex
			var requests []mediaRequest
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
				var request mediaRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				requests = append(requests, request)
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				reply := "gif recognized"
				if request.Model == "caption" {
					reply = "six animation keyframes"
				}
				if _, err := fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply); err != nil {
					t.Error(err)
				}
			})
			t.Cleanup(upstream.Close)
			configuration, err := json.Marshal(map[string]any{
				"providers": []any{map[string]any{"custom": map[string]any{"name": "scripted", "protocol": "openai-compatible", "base_url": upstream.URL, "api_keys": []any{map[string]any{"key": "test"}}}}},
				"models": []any{
					map[string]any{"name": "chat", "provider": "scripted", "model": "chat", "type": "chat", "max_output_tokens": 1024, "image_input": !test.caption},
					map[string]any{"name": "caption", "provider": "scripted", "model": "caption", "type": "chat", "max_output_tokens": 1024, "image_input": true},
				},
				"chat_model": "chat", "image_caption_model": "caption",
			})
			if err != nil {
				t.Fatal(err)
			}

			h := startGIF(t, string(configuration), test.legacy, test.content)
			owner := h.group("gif", "owner")
			source := h.attachment("picture.gif", "image/gif", test.content)
			result := owner.send(message.Chain{message.Text("/ask describe animation"), message.Image(source)})

			// 2. 损坏的输入在请求前被拦截，文本模型只接收转述。
			if test.invalid {
				if reply := singleText(t, result); !strings.Contains(reply, "media") {
					t.Fatalf("invalid media reply=%q", reply)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(requests) != 0 {
					t.Fatalf("invalid gif reached model: %d requests", len(requests))
				}
				return
			}
			result.RequireReply(t, "gif recognized")
			mu.Lock()
			captured := append([]mediaRequest(nil), requests...)
			mu.Unlock()
			first := captured[0]
			if test.caption {
				if len(captured) != 2 || first.Model != "caption" || captured[1].Model != "chat" || !strings.Contains(string(captured[1].Messages[len(captured[1].Messages)-1].Content), "six animation keyframes") {
					t.Fatalf("caption chain = %+v", captured)
				}
				if images := modelImages(t, captured[1].Messages); len(images) != 0 {
					t.Errorf("text model received %d images", len(images))
				}
			}
			if !strings.Contains(string(first.Messages[len(first.Messages)-1].Content), "Animated GIF (6 frames)") {
				t.Error("missing animation legend")
			}
			requireAnimation(t, "initial", first.Messages)

			if test.legacy {
				owner.say("/legacygif valid").RequireReply(t, "history seeded")
			}
			owner.say("/ask recall").RequireReply(t, "gif recognized")
			mu.Lock()
			last := requests[len(requests)-1]
			mu.Unlock()
			if !test.caption {
				requireAnimation(t, "replay", last.Messages)
				if !strings.Contains(mediaText(t, last.Messages), "Animated GIF (6 frames)") {
					t.Error("missing historical animation legend")
				}
			}
			if test.legacy {
				owner.say("/legacygif broken").RequireReply(t, "history seeded")
				owner.say("/ask recall broken").RequireReply(t, "gif recognized")
				mu.Lock()
				last = requests[len(requests)-1]
				mu.Unlock()
				if len(modelImages(t, last.Messages)) != 0 || !strings.Contains(mediaText(t, last.Messages), "[image]") {
					t.Fatalf("broken historical image replay = %+v", last.Messages)
				}
			}
		})
	}
}

// requireAnimation 按放映顺序核对六帧各自新增的色块，确保拼图没有丢帧或错位。
func requireAnimation(t *testing.T, phase string, messages []mediaMessage) {
	t.Helper()
	images := modelImages(t, messages)
	if len(images) != 1 {
		t.Fatalf("%s: got %d images, want one animation sheet", phase, len(images))
	}
	sheet := images[0]
	if got := sheet.Bounds(); got != image.Rect(0, 0, 32, 18) {
		t.Fatalf("%s: animation bounds=%v, want 32x18", phase, got)
	}
	for index, frame := range []struct {
		x, y int
		want color.RGBA
	}{
		{2, 2, color.RGBA{R: 255, A: 255}}, {13, 3, color.RGBA{B: 255, A: 255}}, {26, 2, color.RGBA{G: 255, A: 255}},
		{2, 14, color.RGBA{R: 255, G: 255, A: 255}}, {16, 14, color.RGBA{G: 255, B: 255, A: 255}}, {28, 12, color.RGBA{R: 255, G: 255, B: 255, A: 255}},
	} {
		if got := color.RGBAModel.Convert(sheet.At(frame.x, frame.y)); got != frame.want {
			t.Errorf("%s: frame %d at (%d,%d)=%v, want %v", phase, index+1, frame.x, frame.y, got, frame.want)
		}
	}
}

// modelImages 解码真实上游请求的所有 PNG 附件，保留模型请求中的图片顺序。
func modelImages(t *testing.T, messages []mediaMessage) []image.Image {
	t.Helper()
	var images []image.Image
	for _, message := range messages {
		if message.Role != "user" || len(message.Content) == 0 || message.Content[0] != '[' {
			continue
		}
		var parts []struct {
			Type     string `json:"type"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if err := json.Unmarshal(message.Content, &parts); err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if part.Type != "image_url" {
				continue
			}
			encoded, ok := strings.CutPrefix(part.ImageURL.URL, "data:image/png;base64,")
			if !ok {
				t.Fatalf("upstream image MIME = %.80s", part.ImageURL.URL)
			}
			content, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := png.Decode(bytes.NewReader(content))
			if err != nil {
				t.Fatalf("decode upstream png: %v", err)
			}
			images = append(images, decoded)
		}
	}
	return images
}

// encodeGIF 构造带偏移及三种处置方式的六帧动图，或一张红色静态图片。
func encodeGIF(t *testing.T, animated bool) []byte {
	t.Helper()
	background := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	palette := color.Palette{background, color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{R: 255, G: 255, A: 255}, color.RGBA{G: 255, B: 255, A: 255}, color.White}
	animation := &gif.GIF{Config: image.Config{ColorModel: palette, Width: 8, Height: 6}}
	bounds := []image.Rectangle{image.Rect(0, 0, 8, 6), image.Rect(1, 1, 3, 3), image.Rect(4, 0, 6, 2), image.Rect(0, 4, 2, 6), image.Rect(4, 4, 6, 6), image.Rect(6, 2, 8, 4)}
	disposals := []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalBackground, gif.DisposalNone, gif.DisposalBackground, gif.DisposalNone}
	if !animated {
		bounds = bounds[:1]
	}
	for index, bounds := range bounds {
		frame := image.NewPaletted(bounds, palette)
		draw.Draw(frame, bounds, image.NewUniform(palette[index+1]), image.Point{}, draw.Src)
		animation.Image = append(animation.Image, frame)
		animation.Delay = append(animation.Delay, 10)
		animation.Disposal = append(animation.Disposal, disposals[index])
	}
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, animation); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func mediaText(t *testing.T, messages []mediaMessage) string {
	var text strings.Builder
	for _, m := range messages {
		if m.Role == "user" {
			text.WriteString(messageText(t, m.Content))
		}
	}
	return text.String()
}
