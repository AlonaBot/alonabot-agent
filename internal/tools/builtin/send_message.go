package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// SendMessageToolName 固定模型可见的富消息发送工具名称。
const SendMessageToolName = "SendMessage"

var sendMessageTool = messageTool{
	spec:         toolapi.OperationSpec{Name: "agent/send_message", Description: "Send a message through the active adapter", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	bind:         bindSendMessage,
	bodyToolName: SendMessageToolName,
}

type messageSender interface {
	Formats() []message.Format
	SupportedSources(message.Format) ([]string, bool)
	SendMessage(tools.Approval, []json.RawMessage, bool) (tools.AgentToolResult, error)
}

func bindSendMessage(spec toolapi.OperationSpec, r MessageRound, _ *tools.Catalog) tools.Tool {
	return tools.NewLocalResult(spec.Name, sendDefinition(r), func(_ context.Context, approve tools.Approval, arguments json.RawMessage) (tools.AgentToolResult, error) {
		return sendMessage(r, approve, arguments)
	})
}

// sendMessage 将原始片段交给消息模块，按执行时已有的附件解析来源。
func sendMessage(r messageSender, approve tools.Approval, arguments json.RawMessage) (tools.AgentToolResult, error) {
	var input struct {
		Parts     []json.RawMessage `json:"parts"`
		Terminate bool              `json:"terminate"`
	}
	if err := httpapi.DecodeMessageArguments(arguments, &input); err != nil {
		return tools.AgentToolResult{}, err
	}
	return r.SendMessage(approve, input.Parts, input.Terminate)
}

// sendDefinition 逐格式读取一次本轮能力，说明保留各格式的顺序，Schema 使用来源并集。
func sendDefinition(r messageSender) provider.Tool {
	var allSources []string
	var out strings.Builder
	out.WriteString("Use SendMessage only for rich messages such as media, mentions, buttons, quotes or forwards. The response body is your reply and is sent automatically to the current chat. Write ordinary text there using actual newline characters (\\n). Adjacent text parts concatenate inline on the platform; put any needed newline inside one text part. Use text or markdown parts only alongside rich content. When this message completes the reply, call SendMessage alone with terminate=true and no separate body. Do not repeat sent content in the response body. Call GetMessageFormat to check fields and combinations. Resend only parts marked resend_safe; if delivery status is unknown, tell the user and stop resending. Standard format status for this target:")
	for _, format := range r.Formats() {
		fmt.Fprintf(&out, " %s=%s", format.Name, format.Status)
		if messaging.IsMediaFormat(format.Name) {
			sources, unknown := r.SupportedSources(format)
			for _, source := range sources {
				if !slices.Contains(allSources, source) {
					allSources = append(allSources, source)
				}
			}
			if unknown {
				fmt.Fprintf(&out, " sources=unknown (may try %s)", strings.Join(sources, ","))
			} else {
				fmt.Fprintf(&out, " sources=[%s]", strings.Join(sources, ","))
			}
		}
		out.WriteByte(';')
	}
	out.WriteString(" Request recursive forward fields, combination details and platform extension formats through GetMessageFormat. Choose exactly one source listed for the format. Use attachment only with an input path or generated image reference already supplied in this round. local_path uploads as media_ref, requires an interactive Core Admin and confirmation of the absolute path before reading; unknown media_ref support remains an attempt. The tool returns all physical delivery statuses and confirmed message_refs.")
	return provider.Tool{Name: SendMessageToolName, Description: out.String(), InputSchema: sendSchema(allSources)}
}

// sendSchema 只展示当前目标和权限允许的来源，具体组合由消息模块校验。
func sendSchema(sources []string) json.RawMessage {
	// 1. 组装常见富消息字段，媒体来源按本轮能力收窄。
	button := map[string]any{
		"type": "object", "required": []string{"label"}, "additionalProperties": false,
		"properties": map[string]any{
			"label": map[string]any{"type": "string"},
			"url":   map[string]any{"type": "string"},
		},
	}
	properties := map[string]any{
		"type":        map[string]any{"type": "string", "description": "Standard: text, markdown, image, video, voice, file, mention, quote, forward, buttons; or a declared format discovered with GetMessageFormat."},
		"text":        map[string]any{"type": "string"},
		"content":     map[string]any{"type": "string"},
		"source":      messageSourceSchema(sources),
		"caption":     map[string]any{"type": "string"},
		"filename":    map[string]any{"type": "string"},
		"mime":        map[string]any{"type": "string"},
		"user_id":     map[string]any{"type": "string"},
		"display":     map[string]any{"type": "string"},
		"message_ref": map[string]any{"type": "string"},
		"rows":        map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": button}},
		"nodes":       map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Get forward format for recursive node fields."},
		"version":     map[string]any{"type": "integer", "minimum": 1},
		"payload":     map[string]any{},
	}

	// 2. 实体沿用 SDK 定义；递归节点和扩展详情由 GetMessageFormat 按需提供。
	for _, format := range message.StandardFormats() {
		if format.Name == string(message.StandardText) {
			var schema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			}
			// 标准格式由 SDK 固定定义，解析失败属于程序错误。
			if err := json.Unmarshal(format.SchemaJSON, &schema); err != nil {
				panic(err)
			}
			properties["entities"] = schema.Properties["entities"]
		}
	}
	part := map[string]any{"type": "object", "properties": properties, "required": []string{"type"}, "additionalProperties": false}
	parts := map[string]any{"type": "array", "minItems": 1, "items": part}
	encoded, err := json.Marshal(map[string]any{
		"type": "object", "properties": map[string]any{"parts": parts, "terminate": map[string]any{"type": "boolean", "description": "Set true only for a complete reply. Omit or set false for progress or intermediate sends."}},
		"required": []string{"parts"}, "additionalProperties": false,
	})
	if err != nil {
		panic(err)
	}
	return encoded
}

// messageSourceSchema 只声明目标支持的来源，具体附件路径由输入和工具结果提供。
func messageSourceSchema(sources []string) map[string]any {
	properties := map[string]any{}
	for _, name := range sources {
		field := map[string]any{"type": "string", "minLength": 1}
		properties[name] = field
	}
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
}
