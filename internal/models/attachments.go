package models

import (
	"slices"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// AttachmentModalities 汇总本次对话候选协议能接收的附件模态，供下载前筛选。
func (s *Registry) AttachmentModalities(selected *Model) map[string]bool {
	allowed := make(map[string]bool)
	for _, m := range s.chatCandidates(selected, true) {
		for _, modality := range []string{"audio", "video", "file"} {
			if m.acceptsModality(modality) {
				allowed[modality] = true
			}
		}
	}
	return allowed
}

func (m *Model) acceptsModality(modality string) bool {
	protocol := m.Provider.Protocol
	return slices.Contains(m.InputModalities, modality) && (protocol == provider.GeminiGenerateContent ||
		modality == "audio" && (protocol == provider.OpenAI || protocol == provider.OpenAICompatible))
}

// fitAttachments 只改本次尝试的副本，保留工具循环和下一候选所需的原件与占位。
func (m *Model) fitAttachments(messages []provider.Message) []provider.Message {
	first := slices.IndexFunc(messages, func(msg provider.Message) bool { return len(msg.Inline) > 0 })
	if first < 0 {
		return messages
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
		target.Inline = nil
		for _, part := range messages[i].Inline {
			marker := part.Marker
			switch {
			case !m.acceptsModality(part.Modality()) || m.Provider.Protocol != provider.GeminiGenerateContent && part.ChatAudioFormat() == "":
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
	return out
}
