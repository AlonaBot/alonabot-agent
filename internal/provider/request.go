package provider

import (
	"errors"
	"fmt"

	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// ValidateRequest 校验远端模型 ID、消息角色、工具参数对象与输出上限。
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
		if len(m.Images) > 0 && m.Role != RoleUser {
			return errors.New("images require user role")
		}
		for _, image := range m.Images {
			switch image.MediaType {
			case "image/jpeg", "image/png", "image/gif", "image/webp":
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
		return transport.ErrMissingModelOrKey
	}

	return nil
}
