package provider

import (
	"encoding/base64"
	"strings"
)

const (
	// InlineLimit 按 Gemini 图片和视频文档的整请求 20 MB 上限扣除 Base64 的 4/3 膨胀，并为正文留余量。
	InlineLimit = 14 << 20
	// AudioWAV 标识 WAV 音频。
	AudioWAV = "audio/wav"
	// AudioMP3 标识 MPEG Layer III 音频。
	AudioMP3 = "audio/mpeg"
	// PDF 标识可内联的 PDF 文档。
	PDF = "application/pdf"
)

// Modality 将已识别的 MIME 映射到模型输入能力，PDF 归入文件。
func (a InlineAttachment) Modality() string {
	if a.MediaType == PDF {
		return "file"
	}
	modality, _, _ := strings.Cut(a.MediaType, "/")
	return modality
}

// ChatAudioFormat 返回 Chat 可编码的音频格式，空串表示协议不支持。
func (a InlineAttachment) ChatAudioFormat() string {
	switch a.MediaType {
	case AudioWAV:
		return "wav"
	case AudioMP3:
		return "mp3"
	}
	return ""
}

// Block 保存模型请求中同一位置的正文或附件，字节与原消息共享。
type Block struct {
	Text  string
	Media *InlineAttachment
}

// Blocks 优先沿用调用方的顺序，历史消息保留原来的图片、附件和正文顺序。
func (m Message) Blocks() []Block {
	if m.Ordered != nil {
		return m.Ordered
	}
	var blocks []Block
	for _, image := range m.Images {
		blocks = append(blocks, Block{Media: &InlineAttachment{MediaType: image.MediaType, Bytes: image.Data}})
	}
	for i := range m.Inline {
		blocks = append(blocks, Block{Media: &m.Inline[i]})
	}
	if m.Content != "" {
		blocks = append(blocks, Block{Text: m.Content})
	}
	return blocks
}

// DataURL 将图片按原始 MIME 与标准 Base64 编码为内联地址。
func (a InlineAttachment) DataURL() string {
	return "data:" + a.MediaType + ";base64," + base64.StdEncoding.EncodeToString(a.Bytes)
}
