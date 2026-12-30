package provider

import (
	"errors"
	"fmt"
	"slices"

	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Provider 请求与入站图片共用的媒体类型。
const (
	// ImageJPEG 标识 JPEG 图片。
	ImageJPEG = "image/jpeg"
	// ImagePNG 标识 PNG 图片。
	ImagePNG = "image/png"
	// ImageGIF 标识 GIF 图片。
	ImageGIF = "image/gif"
	// ImageWebP 标识 WebP 图片。
	ImageWebP = "image/webp"
)

// ValidateRequest 校验远端模型 ID、输出上限、消息角色与载荷、工具名称及输入 Schema 的 JSON 对象格式。
func ValidateRequest(request Request) error {
	if err := ValidateModel(request.Model); err != nil {
		return err
	}

	if request.MaxTokens <= 0 || len(request.Messages) == 0 {
		return errors.New("messages and positive max tokens are required")
	}
	for _, m := range request.Messages {
		if m.Role != RoleSystem && m.Role != RoleUser && m.Role != RoleAssistant {
			return fmt.Errorf("invalid message role %q", m.Role)
		}
		if len(m.ToolCalls) > 0 && m.Role != RoleAssistant {
			return errors.New("tool calls require assistant role")
		}
		if len(m.ToolResults) > 0 && m.Role != RoleUser {
			return errors.New("tool results require user role")
		}
		if len(m.Inline) > 0 && m.Role != RoleUser {
			return errors.New("inline attachments require user role")
		}
		if len(m.Images) > 0 && m.Role != RoleUser {
			return errors.New("images require user role")
		}
		for _, image := range m.Images {
			switch image.MediaType {
			case ImageJPEG, ImagePNG, ImageGIF, ImageWebP:
			default:
				return fmt.Errorf("unsupported image media type %q", image.MediaType)
			}
			if len(image.Data) == 0 {
				return errors.New("image data is required")
			}
		}
		for _, result := range m.ToolResults {
			if result.ToolCallID == "" {
				return errors.New("tool result call ID is required")
			}
		}
	}
	names := make(map[string]bool, len(request.Tools))
	for _, tool := range request.Tools {
		if tool.Name == "" || names[tool.Name] {
			return errors.New("tool names must be non-empty and unique")
		}
		names[tool.Name] = true
		if !transport.IsJSONObject(tool.InputSchema) {
			return fmt.Errorf("input schema of tool %q must be a JSON object", tool.Name)
		}
	}
	return nil
}

// ValidateModel 检查模型配置或请求是否提供了远端模型 ID。
func ValidateModel(model string) error {
	if model == "" {
		return errors.New("provider model is required")
	}

	return nil
}

// JoinUserText 为要求角色交替的聊天模板合并相邻用户文本，保留图片位置和工具结果边界。
func (request Request) JoinUserText() []Message {
	messages := make([]Message, 0, len(request.Messages))
	for _, m := range request.Messages {
		if m.Role == RoleUser && len(m.Images) == 0 && len(m.Inline) == 0 && len(m.ToolResults) == 0 && len(messages) > 0 {
			previous := &messages[len(messages)-1]
			if previous.Role == RoleUser && len(previous.ToolResults) == 0 {
				if previous.Ordered != nil {
					previous.Ordered = append(slices.Clip(previous.Ordered), Block{Text: "\n\n" + m.Content})
				}
				previous.Content += "\n\n" + m.Content
				continue
			}
		}
		messages = append(messages, m)
	}
	return messages
}

// OrderedEmbeddings 校验按输入顺序返回的向量，区分缺少用量和零用量。
func OrderedEmbeddings(vectors [][]float32, count int, tokens *int) ([][]float32, *Usage, error) {
	var usage *Usage
	if tokens != nil {
		usage = &Usage{InputTokens: tokens}
	}
	if len(vectors) != count {
		return nil, usage, errors.New("provider response must include an embedding vector for each input")
	}
	for i, vector := range vectors {
		if len(vector) == 0 {
			return nil, usage, fmt.Errorf("provider returned empty embedding at index %d", i)
		}
	}
	return vectors, usage, nil
}
