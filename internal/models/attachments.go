package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// AttachmentModalities 汇总本次对话候选协议能接收的附件模态，供下载前筛选。
func (s *Registry) AttachmentModalities(selected *Model) map[string]bool {
	allowed := make(map[string]bool)
	for _, m := range s.chatCandidates(selected, true) {
		for _, modality := range []string{"audio", "video", "file"} {
			if m.AcceptsModality(modality) {
				allowed[modality] = true
			}
		}
	}
	return allowed
}

// AcceptsModality 核对模型声明和聊天协议的附件编码能力。
func (m *Model) AcceptsModality(modality string) bool {
	protocol := m.Provider.Protocol
	return slices.Contains(m.InputModalities, modality) && (protocol == provider.GeminiGenerateContent ||
		modality == "audio" && (protocol == provider.OpenAI || protocol == provider.OpenAICompatible))
}

// AcceptsInline 判断候选模型能否按实际 MIME 直接发送非图片附件。
func (m *Model) AcceptsInline(part provider.InlineAttachment) bool {
	return m.AcceptsModality(part.Modality()) && (m.Provider.Protocol == provider.GeminiGenerateContent || part.ChatAudioFormat() != "")
}

// fitAttachments 只改本次尝试的副本，保留工具循环和下一候选所需的原件与占位。
func (m *Model) fitAttachments(messages []provider.Message) ([]provider.Message, error) {
	first := slices.IndexFunc(messages, func(msg provider.Message) bool { return len(msg.Inline) > 0 })
	if first < 0 {
		return messages, nil
	}
	remaining := provider.InlineLimit
	for _, msg := range messages {
		for _, image := range msg.Images {
			remaining -= len(image.Data)
		}
	}
	out := slices.Clone(messages)
	for i := first; i < len(out); i++ {
		target := &out[i]
		if target.Ordered != nil {
			for _, part := range target.Inline {
				if !m.AcceptsInline(part) {
					return nil, fmt.Errorf("%w: %s cannot encode %s", ErrUnsupportedInput, m.Name, part.MediaType)
				}
				remaining -= len(part.Bytes)
				if remaining < 0 {
					return nil, fmt.Errorf("%w: inline attachments exceed %d bytes", ErrUnsupportedInput, provider.InlineLimit)
				}
			}
			continue
		}
		target.Inline = nil
		for _, part := range messages[i].Inline {
			marker := part.Marker
			switch {
			case !m.AcceptsInline(part):
				marker += " (model unsupported)"
			case len(part.Bytes) > remaining:
				marker += " (too large)"
			default:
				remaining -= len(part.Bytes)
				target.Inline = append(target.Inline, part)
			}
			if !strings.Contains(target.Content, part.Marker) {
				// 钩子替换正文时可能已移除原占位。
				target.Content += "\n" + marker + "]"
			} else if marker != part.Marker {
				target.Content = strings.Replace(target.Content, part.Marker, marker, 1)
			}
		}
	}
	return out, nil
}
