package models

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"log/slog"
	"slices"

	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// fitImages 按本次请求实际附图的顺序补充图例，移除无视觉能力模型的工具附图，缩放失败时保留原图。
func (m *Model) fitImages(messages []provider.Message) []provider.Message {
	var out []provider.Message
	for i, msg := range messages {
		if len(msg.Images) == 0 {
			continue
		}
		if out == nil {
			out = slices.Clone(messages)
		}
		if len(msg.ToolResults) > 0 && !m.AcceptsImages() {
			out[i].Images = nil
			continue
		}
		for j, src := range msg.Images {
			if src.Legend != "" {
				out[i].Content += fmt.Sprintf("\nimage %d: %s\n", j+1, src.Legend)
			}
		}
		if msg.Ordered != nil && out[i].Content != msg.Content {
			out[i].Ordered = append(slices.Clip(msg.Ordered), provider.Block{Text: out[i].Content[len(msg.Content):]})
		}
		if m.ImageMaxEdge == 0 {
			continue
		}
		out[i].Images = slices.Clone(msg.Images)
		for j, src := range msg.Images {
			resized, err := m.resizeImage(src)
			if err != nil {
				slog.Warn("Agent could not resize an image; sending the original", "model", m.Name, "error", err)
				continue
			}
			out[i].Images[j] = resized
		}
		if msg.Ordered != nil {
			out[i].Ordered = slices.Clone(out[i].Ordered)
			index := 0
			for k, b := range msg.Ordered {
				if b.Media != nil && b.Media.Modality() == config.ModalityImage {
					image := out[i].Images[index]
					out[i].Ordered[k].Media = &provider.InlineAttachment{MediaType: image.MediaType, Bytes: image.Data}
					index++
				}
			}
		}
	}
	if out == nil {
		return messages
	}
	return out
}

// resizeImage 对超限图片解码首帧，按最长边等比缩放并选择输出编码。
func (m *Model) resizeImage(src provider.Image) (provider.Image, error) {
	// 1. 先读尺寸，边长合规时保留原始编码和动画。
	size, format, err := image.DecodeConfig(bytes.NewReader(src.Data))
	if err != nil {
		return src, err
	}
	edge := max(size.Width, size.Height)
	if edge <= m.ImageMaxEdge {
		return src, nil
	}

	// 2. 使用画布尺寸保留 GIF 首帧的偏移。
	frame, _, err := image.Decode(bytes.NewReader(src.Data))
	if err != nil {
		return src, err
	}
	scale := func(n int) int { return max(1, (n*m.ImageMaxEdge+edge/2)/edge) }
	dst := image.NewRGBA(image.Rect(0, 0, scale(size.Width), scale(size.Height)))
	draw.CatmullRom.Scale(dst, dst.Bounds(), frame, image.Rect(0, 0, size.Width, size.Height), draw.Src, nil)

	// 3. keep 对缺少目标编码器的格式按透明度选择静态格式。
	if m.ImageFormat != config.ImageKeep {
		format = m.ImageFormat
	} else if format != config.ImageJPEG && format != config.ImagePNG {
		format = config.ImagePNG
		if dst.Opaque() {
			format = config.ImageJPEG
		}
	}
	var buf bytes.Buffer
	if format == config.ImageJPEG {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: m.ImageQuality})
	} else {
		err = png.Encode(&buf, dst)
	}
	if err != nil {
		return src, err
	}
	return provider.Image{Data: buf.Bytes(), MediaType: "image/" + format}, nil
}
