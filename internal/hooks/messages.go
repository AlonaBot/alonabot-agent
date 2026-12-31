package hooks

import (
	"encoding/json"
	"slices"
	"strings"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// hookName 优先采用目录中按完整来源分配的旧名。
func hookName(t provider.Tool) string {
	if t.HookAlias != "" {
		return t.HookAlias
	}
	return agenttools.HookName(t.Name)
}

// hookTools 复制 Provider 工具目录为钩子可读的工具声明。
func hookTools(tools []provider.Tool) []hook.Tool {
	var result []hook.Tool
	for _, t := range tools {
		result = append(result, hook.Tool{Name: hookName(t), Description: t.Description, InputSchema: t.InputSchema})
	}
	return result
}

// providerTools 将钩子最终保留的工具声明转换回 Provider 目录。
func providerTools(tools []hook.Tool, original []provider.Tool) []provider.Tool {
	byName := make(map[string]provider.Tool, len(original))
	for _, t := range original {
		byName[hookName(t)] = t
	}
	var result []provider.Tool
	for _, t := range tools {
		result = append(result, byName[t.Name])
	}
	return result
}

// hookMessages 将压缩前历史转为钩子消息视图，保留工具调用及结果关联。
func hookMessages(messages []provider.Message) []hook.Message {
	var result []hook.Message
	for _, m := range messages {
		if m.Role == provider.RoleSystem {
			continue
		}
		v := hook.Message{Role: hook.Role(m.Role), Text: m.Content}
		for _, image := range m.Images {
			v.Media = append(v.Media, hook.MediaMetadata{Modality: agentconfig.ModalityImage, MIME: image.MediaType, Size: uint64(len(image.Data))})
		}
		for _, part := range m.Inline {
			v.Media = append(v.Media, hook.MediaMetadata{Modality: part.Modality(), MIME: part.MediaType, Size: uint64(len(part.Bytes))})
		}
		for _, c := range m.ToolCalls {
			v.ToolCalls = append(v.ToolCalls, agentapi.ToolCall{Name: agenttools.HookName(c.Name), CallID: c.ID, Arguments: c.Arguments})
			if len(c.Replay) > 0 {
				if v.Replay == nil {
					v.Replay = make(map[string]json.RawMessage)
				}
				v.Replay[c.ID] = c.Replay
			}
		}
		if len(m.ToolResults) == 0 {
			result = append(result, v)
		}
		for _, t := range m.ToolResults {
			result = append(result, hook.Message{Role: hook.RoleTool, Text: t.Content, ToolResult: &agentapi.ToolResult{Call: agentapi.ToolCall{CallID: t.ToolCallID}, Text: t.Content}})
		}
	}
	return result
}

// providerMessages 将钩子消息转换回 Provider 消息，并把工具结果归入对应的用户消息。
func providerMessages(messages []hook.Message) []provider.Message {
	var result []provider.Message
	for _, m := range messages {
		v := provider.Message{Role: string(m.Role), Content: m.Text}
		for _, c := range m.ToolCalls {
			v.ToolCalls = append(v.ToolCalls, provider.ToolCall{Name: agenttools.ModelName(c.Name), ID: c.CallID, Arguments: c.Arguments, Replay: m.Replay[c.CallID]})
		}
		if m.ToolResult != nil {
			v.Role = provider.RoleUser
			v.ToolResults = []provider.ToolResult{{ToolCallID: m.ToolResult.Call.CallID, Content: m.ToolResult.Text}}
		}
		result = append(result, v)
	}
	return result
}

// applyPublicMedia 按独立请求的原始位置补入公开内容，令牌仅留在调用方的消息里。
func applyPublicMedia(view []hook.Message, messages []llm.Message) {
	for i, message := range messages {
		view[i].Content = PublicParts(message.Content)
		view[i].Media = Metadata(message.Media())
	}
}

// Metadata 只将媒体描述投影到钩子视图，授权留在调用方。
func Metadata(parts []aiapi.MediaPart) []hook.MediaMetadata {
	var result []hook.MediaMetadata
	for _, part := range parts {
		result = append(result, hook.MediaMetadata{Modality: part.Modality(), MIME: part.MIME, Size: part.Size, Filename: part.Filename})
	}
	return result
}

// PublicParts 隐去令牌，钩子只接收正文和附件元数据。
func PublicParts(parts []aiapi.Part) []aiapi.Part {
	out := slices.Clone(parts)
	for i, p := range out {
		if p.Media != nil {
			m := *p.Media
			m.Token = ""
			out[i].Media = &m
		}
	}
	return out
}

func textParts(text string) []aiapi.Part {
	if text == "" {
		return nil
	}
	return []aiapi.Part{aiapi.Text(text)}
}

func publicResponse(response llm.Response) llm.Response {
	response.Content = PublicParts(response.Content)
	return response
}

// publicResult 复制钩子视图内的步骤，保留原调用方持有的发送授权。
func publicResult(result agentapi.RunResult) agentapi.RunResult {
	result.Content = PublicParts(result.Content)
	result.Steps = slices.Clone(result.Steps)
	for i, step := range result.Steps {
		if step.Model != nil {
			result.Steps[i].Model = new(publicResponse(*step.Model))
		}
	}
	return result
}

// applyContent 在独立请求的媒体解析前保留钩子改写后的分段文字。
func applyContent(view []hook.Message, messages []provider.Message) {
	for i, m := range view {
		if len(m.Media) == 0 {
			continue
		}
		for _, part := range m.Content {
			messages[i].Ordered = append(messages[i].Ordered, provider.Block{Text: part.Text})
		}
	}
}

// restoreMessagePayloads 按已校验的位置恢复媒体，按调用 ID 恢复原始 Replay；钩子只改写工具名和参数。
func restoreMessagePayloads(model *models.Model, patched, original []provider.Message) {
	originals := make(map[string]provider.ToolCall)
	index := 0
	for _, message := range original {
		if message.Role == provider.RoleSystem {
			continue
		}
		if len(message.ToolResults) > 0 {
			index += len(message.ToolResults)
			continue
		}
		if message.Ordered != nil && index < len(patched) && patched[index].Content == message.Content {
			patched[index].Ordered = message.Ordered
		}
		if len(message.Inline) > 0 {
			patched[index].Inline = message.Inline
		}
		if len(message.Images) > 0 {
			if model.AcceptsImages() {
				patched[index].Images = message.Images
			} else {
				patched[index].Content = agentmemory.PrependImages(patched[index].Content, len(message.Images))
			}
		}
		for _, call := range message.ToolCalls {
			originals[call.ID] = call
		}
		index++
	}

	for mi := range patched {
		for ci, call := range patched[mi].ToolCalls {
			call.Replay = nil
			if saved, ok := originals[call.ID]; ok {
				saved.Name = call.Name
				saved.Arguments = call.Arguments
				call = saved
			}
			patched[mi].ToolCalls[ci] = call
		}
	}
}

// preserveMessageMedia 校验替换消息的角色和媒体位置，原地恢复可信的媒体描述和引用属性。
func preserveMessageMedia(view, nextMessages []hook.Message) error {
	for _, m := range nextMessages {
		if m.Role != hook.RoleUser && m.Role != hook.RoleAssistant && m.Role != hook.RoleTool {
			return errcode.InvalidArgument.New("invalid hook message role")
		}
	}
	for i := range nextMessages {
		nextMessages[i].Media = nil
		if i >= len(view) || len(view[i].Media) == 0 {
			nextMessages[i].Content = nil
		}
	}
	for i, m := range view {
		if len(m.Media) > 0 {
			if i >= len(nextMessages) || nextMessages[i].Role != m.Role {
				return errcode.InvalidArgument.New("hook must preserve media message positions and roles")
			}
			next := &nextMessages[i]
			if len(next.Content) == 0 {
				next.Content = m.Content
			}
			if len(next.Content) != len(m.Content) {
				return errcode.InvalidArgument.New("hook changed media layout")
			}
			for j, part := range m.Content {
				if (part.Media == nil) != (next.Content[j].Media == nil) {
					return errcode.InvalidArgument.New("hook changed media position")
				}
				next.Content[j].Media = part.Media
				next.Content[j].Quoted = part.Quoted
			}
			if len(m.Content) > 0 && next.Text != m.Text && aiapi.PlainText(next.Content) != next.Text {
				return errcode.InvalidArgument.New("edit ordered content to preserve media positions")
			}
			if next.Text == m.Text && aiapi.PlainText(next.Content) != aiapi.PlainText(m.Content) {
				next.Text = strings.Replace(m.Text, aiapi.PlainText(m.Content), aiapi.PlainText(next.Content), 1)
			}
			next.Media = m.Media
		}
	}
	return nil
}
