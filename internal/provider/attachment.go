package provider

import "strings"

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
