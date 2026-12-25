package agent_test

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
)

// TestGIFImages 经真实 Core 媒体读取、Agent、SQLite 历史和上游请求验证 GIF 识别及错误反馈。
func TestGIFImages(t *testing.T) {
	// 1. 在内存构造静态、动态、透明及非法 GIF，预期像素独立于合成实现。
	static := encodeGIF(t, false, false)
	animated := encodeGIF(t, true, false)
	transparent := encodeGIF(t, true, true)
	oversized := bytes.Clone(static)
	binary.LittleEndian.PutUint16(oversized[6:8], 65535)
	binary.LittleEndian.PutUint16(oversized[8:10], 65535)
	long := repeatedGIF(t, 300, 1, 1)
	tooManyPixels := repeatedGIF(t, 5, 4096, 4096)
	legacy87 := bytes.Clone(static)
	copy(legacy87[:6], "GIF87a")
	tests := []struct {
		name        string
		mime        string
		content     []byte
		animation   bool
		transparent bool
		caption     bool
		legacy      bool
		invalid     bool
		blackBounds image.Rectangle
	}{
		{name: "static_parameters", mime: "IMAGE/GIF; charset=binary", content: static},
		{name: "static_sniff", content: static},
		{name: "static_wrong_mime", mime: "image/jpeg", content: static},
		{name: "static_generic_mime", mime: "application/octet-stream", content: static},
		{name: "static_gif87a", content: legacy87},
		{name: "static_resize", mime: "image/gif", content: repeatedGIF(t, 1, 2048, 1024), blackBounds: image.Rect(0, 0, 1024, 512)},
		{name: "two_frame_resize", mime: "image/gif", content: repeatedGIF(t, 2, 2048, 1024), blackBounds: image.Rect(0, 0, 1024, 258)},
		{name: "three_frame_grid", mime: "image/gif", content: repeatedGIF(t, 3, 8, 6), blackBounds: image.Rect(0, 0, 22, 18)},
		{name: "animation_disposal", mime: "image/gif", content: animated, animation: true},
		{name: "animation_transparency", mime: "image/gif", content: transparent, animation: true, transparent: true},
		{name: "caption_fallback", mime: "image/gif", content: animated, animation: true, caption: true},
		{name: "legacy_history", mime: "image/gif", content: animated, animation: true, legacy: true},
		{name: "corrupt", mime: "image/gif", content: []byte("GIF89a broken"), invalid: true},
		{name: "truncated", mime: "image/gif", content: animated[:len(animated)-2], invalid: true},
		{name: "oversized_canvas", mime: "image/gif", content: oversized, invalid: true},
		{name: "long_animation", mime: "image/gif", content: long, blackBounds: image.Rect(0, 0, 1, 1)},
		{name: "pixel_limit_prefix", mime: "image/gif", content: tooManyPixels, blackBounds: image.Rect(0, 0, 1024, 1024)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// 2. 脚本化上游捕获真实协议图片，分别响应视觉、转述和文本模型。
			var mu sync.Mutex
			var requests []gifModelRequest
			upstream := scriptedProvider(func(w http.ResponseWriter, r *http.Request) {
				var request gifModelRequest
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
			defer upstream.Close()
			p := agent.New()
			if test.legacy {
				p.Command("legacygif").Handle(func(c *sdk.CommandContext, args struct {
					Mode string `arg:"mode"`
				}) error {
					db, err := gormdb.Open(c)
					if err != nil {
						return err
					}
					content := test.content
					if args.Mode == "broken" {
						content = []byte("GIF89a broken")
					}
					result := db.Table("conversation_images").Where("number = ?", 1).Updates(map[string]any{"mime": "IMAGE/GIF; charset=binary", "bytes": content})
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected != 1 {
						return fmt.Errorf("expected one historical image, updated %d", result.RowsAffected)
					}
					return c.Reply("history seeded")
				})
			}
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
			h := plugintest.New(t).Plugin(p).Config(p, string(configuration)).Admin("owner").AllowedInstances(p).Start()
			owner := plugintest.User{ID: "owner"}
			chat := plugintest.Group("gif")
			source := h.Fixture(plugintest.InstanceID, "picture", plugintest.Media{Data: test.content, MIME: test.mime, Filename: "picture.gif"})
			result := h.Message(chat, owner, message.Chain{message.Text("/ask describe animation"), message.ImageSegment{Source: source}})

			// 3. 核对错误回复或一图一附件、PNG 像素、文本转述及后续历史回放。
			if test.invalid {
				result.RequireReply(t, "Could not read the attached media or content. Please resend and try again.")
				mu.Lock()
				defer mu.Unlock()
				if len(requests) != 0 {
					t.Fatalf("invalid gif reached model: %d requests", len(requests))
				}
				return
			}
			result.RequireReply(t, "gif recognized")
			mu.Lock()
			captured := append([]gifModelRequest(nil), requests...)
			mu.Unlock()
			first := captured[0]
			if test.caption {
				if len(captured) != 2 || first.Model != "caption" || captured[1].Model != "chat" || !strings.Contains(string(captured[1].Messages[len(captured[1].Messages)-1].Content), "six animation keyframes") {
					t.Errorf("caption chain = %+v", captured)
				}
				if images := modelGIFImages(t, captured[1]); len(images) != 0 {
					t.Errorf("text model received %d images", len(images))
				}
			}
			if test.animation && !strings.Contains(string(first.Messages[len(first.Messages)-1].Content), "Animated GIF (6 frames)") {
				t.Error("missing animation legend")
			}
			if test.name == "pixel_limit_prefix" && !strings.Contains(string(first.Messages[len(first.Messages)-1].Content), "5 frames, first 4 frames only") {
				t.Error("missing partial animation legend")
			}
			images := modelGIFImages(t, first)
			if len(images) != 1 {
				t.Fatalf("first request image count = %d", len(images))
			}
			assertGIFPixels(t, images[0], test.animation, test.transparent, test.blackBounds)
			if test.legacy {
				h.Text(chat, owner, "/legacygif valid").RequireReply(t, "history seeded")
			}
			h.Text(chat, owner, "/ask recall").RequireReply(t, "gif recognized")
			mu.Lock()
			last := requests[len(requests)-1]
			mu.Unlock()
			images = modelGIFImages(t, last)
			if !test.caption {
				if len(images) != 1 {
					t.Fatalf("historical image count = %d", len(images))
				}
				assertGIFPixels(t, images[0], test.animation, test.transparent, test.blackBounds)
				if test.animation && !strings.Contains(string(last.Messages[1].Content), "Animated GIF (6 frames)") {
					t.Error("missing historical animation legend")
				}
			}
			if test.legacy {
				h.Text(chat, owner, "/legacygif broken").RequireReply(t, "history seeded")
				h.Text(chat, owner, "/ask recall broken").RequireReply(t, "gif recognized")
				mu.Lock()
				last = requests[len(requests)-1]
				mu.Unlock()
				if len(modelGIFImages(t, last)) != 0 || !strings.Contains(string(last.Messages[1].Content), "[image]") {
					t.Fatalf("broken historical image replay = %+v", last.Messages)
				}
			}
		})
	}
}

// gifModelRequest 捕获图片集成测试实际发送的 Chat Completions 请求。
type gifModelRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// modelGIFImages 解码真实上游请求的所有 PNG 附件，保留模型请求中的图片顺序。
func modelGIFImages(t *testing.T, request gifModelRequest) []image.Image {
	t.Helper()
	var images []image.Image
	for _, message := range request.Messages {
		if len(message.Content) == 0 || message.Content[0] != '[' {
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
func encodeGIF(t *testing.T, animated, transparent bool) []byte {
	t.Helper()
	background := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	if transparent {
		background = color.RGBA{}
	}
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
		if transparent {
			frame.SetColorIndex(bounds.Max.X-1, bounds.Max.Y-1, 0)
		}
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

// repeatedGIF 构造重复帧输入，通过真实媒体入口验证解码前的数量与像素预算。
func repeatedGIF(t *testing.T, count, width, height int) []byte {
	t.Helper()
	frame := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.Black, color.White})
	animation := &gif.GIF{}
	for range count {
		animation.Image = append(animation.Image, frame)
		animation.Delay = append(animation.Delay, 0)
	}
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, animation); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

// assertGIFPixels 核对整张静态图或六帧拼图的尺寸、时间顺序、透明与背景恢复。
func assertGIFPixels(t *testing.T, decoded image.Image, animated, transparent bool, blackBounds image.Rectangle) {
	t.Helper()
	if !blackBounds.Empty() {
		if decoded.Bounds() != blackBounds {
			t.Fatalf("scaled png bounds = %v, want %v", decoded.Bounds(), blackBounds)
		}
		if pixel := color.RGBAModel.Convert(decoded.At(blackBounds.Dx()/4, blackBounds.Dy()/4)); pixel != (color.RGBA{A: 255}) {
			t.Fatalf("scaled png pixel = %v, want opaque black", pixel)
		}
		return
	}
	wantBounds := image.Rect(0, 0, 8, 6)
	if animated {
		wantBounds = image.Rect(0, 0, 32, 18)
	}
	if decoded.Bounds() != wantBounds {
		t.Fatalf("png bounds = %v, want %v", decoded.Bounds(), wantBounds)
	}
	red := color.RGBA{R: 255, A: 255}
	checks := map[image.Point]color.RGBA{image.Pt(0, 0): red, image.Pt(7, 5): red}
	if animated {
		background := color.RGBA{R: 10, G: 20, B: 30, A: 255}
		if transparent {
			background = color.RGBA{}
		}
		checks = map[image.Point]color.RGBA{
			image.Pt(2, 2):   red,
			image.Pt(13, 3):  {B: 255, A: 255},
			image.Pt(3, 11):  red,
			image.Pt(6, 10):  background,
			image.Pt(2, 14):  {R: 255, G: 255, A: 255},
			image.Pt(26, 14): background,
			image.Pt(28, 12): {R: 255, G: 255, B: 255, A: 255},
			image.Pt(16, 14): {G: 255, B: 255, A: 255},
			image.Pt(26, 2):  {G: 255, A: 255},
			image.Pt(12, 14): {R: 255, G: 255, A: 255},
		}
		if transparent {
			checks[image.Pt(9, 7)] = color.RGBA{}
			checks[image.Pt(14, 4)] = red
		}
	}
	for point, want := range checks {
		if got := color.RGBAModel.Convert(decoded.At(point.X, point.Y)).(color.RGBA); got != want {
			t.Errorf("png pixel %v = %v, want %v", point, got, want)
		}
	}
}
