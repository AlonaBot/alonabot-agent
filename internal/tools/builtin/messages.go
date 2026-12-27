package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

const (
	// SendMessageToolName 固定模型可见的富消息发送工具名称。
	SendMessageToolName   = "SendMessage"
	messageFormatToolName = "GetMessageFormat"
)

// AddMessageTools 按本轮图片能力、格式策略和目标声明登记富消息工具。
func AddMessageTools(r *messaging.Round, catalog *tools.Catalog) {
	addImageTools(r, catalog)
	addMessageChanges(r, catalog)
	r.EnableFormatRestoration(catalog.Policy(MessageFormatOperation))
	catalog.AddLocal(tools.NewLocalResult(sendMessageOperation, sendDefinition(r), func(_ context.Context, approve tools.Approval, arguments json.RawMessage) (tools.AgentToolResult, error) {
		var input struct {
			Parts     []json.RawMessage `json:"parts"`
			Terminate bool              `json:"terminate"`
		}
		if err := httpapi.DecodeMessageArguments(arguments, &input); err != nil {
			return tools.AgentToolResult{}, err
		}
		return r.SendMessage(approve, input.Parts, input.Terminate)
	}))
	catalog.AddLocal(tools.NewLocal(MessageFormatOperation, provider.Tool{
		Name:        messageFormatToolName,
		Description: "Inspect message formats supported by this target. Set type (and optionally version) for complete fields, limits and a sendable example; add combine_with for combination rules. Use query and cursor to discover platform extensions by purpose.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"type":{"type":"string"},"version":{"type":"integer","minimum":1},"combine_with":{"type":"array","items":{"type":"string"}},"query":{"type":"string"},"cursor":{"type":"string"}},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		return getMessageFormat(r, approve, arguments)
	}))
}

// AddAttachments 扩充当前轮次的附件枚举，仅刷新仍在允许列表中的发送工具。
func AddAttachments(r *messaging.Round, catalog *tools.Catalog, attachments map[string]message.MediaSource) {
	if len(attachments) == 0 {
		return
	}
	r.AddAttachments(attachments)
	catalog.ReplaceDefinition(sendDefinition(r))
}

// sendDefinition 按当前轮次的目标声明和可用附件构建发送工具。
func sendDefinition(r *messaging.Round) provider.Tool {
	return provider.Tool{
		Name:        SendMessageToolName,
		Description: sendDescription(r),
		InputSchema: sendSchema(r),
	}
}

// sendDescription 说明目标支持状态、富消息用途及投递回执的处理要求。
func sendDescription(r *messaging.Round) string {
	var out strings.Builder
	out.WriteString("Use SendMessage only for rich messages such as media, mentions, buttons, quotes or forwards. The response body is your reply and is sent automatically to the current chat. Write ordinary text there using actual newline characters (\\n). Adjacent text parts concatenate inline on the platform; put any needed newline inside one text part. Use text or markdown parts only alongside rich content. When this message completes the reply, call SendMessage alone with terminate=true and no separate body. Do not repeat sent content in the response body. Call GetMessageFormat to check fields and combinations. Resend only parts marked resend_safe; if delivery status is unknown, tell the user and stop resending. Standard format status for this target:")
	for _, format := range r.Formats() {
		fmt.Fprintf(&out, " %s=%s", format.Name, format.Status)
		if messaging.IsMediaFormat(format.Name) {
			sources, unknown := r.MessageSources(format)
			if unknown {
				fmt.Fprintf(&out, " sources=unknown (may try %s)", strings.Join(sources, ","))
			} else {
				fmt.Fprintf(&out, " sources=[%s]", strings.Join(sources, ","))
			}
		}
		out.WriteByte(';')
	}
	out.WriteString(" Request recursive forward fields, combination details and platform extension formats through GetMessageFormat. Choose exactly one source listed for the format. attachment uses a path or generated image reference from this round. local_path uploads as media_ref, requires an interactive Core Admin and confirmation of the absolute path before reading; unknown media_ref support remains an attempt. The tool returns all physical delivery statuses and confirmed message_refs.")
	return out.String()
}

// sendSchema 生成常见富消息字段的扁平对象 Schema，媒体组合由服务端按目标声明校验。
func sendSchema(r *messaging.Round) json.RawMessage {
	// 1. 按格式与当前权限收窄媒体来源，只列常见字段。
	var sources []string
	for _, format := range r.Formats() {
		if !messaging.IsMediaFormat(format.Name) {
			continue
		}
		available, _ := r.MessageSources(format)
		for _, name := range available {
			if !slices.Contains(sources, name) {
				sources = append(sources, name)
			}
		}
	}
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
		"entities":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "UTF-16 entities; get text format for complete fields."},
		"content":     map[string]any{"type": "string"},
		"source":      messageSourceSchema(r, sources),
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

// messageSourceSchema 列出当前轮次可用的媒体来源，附件字段包含可引用的输入路径。
func messageSourceSchema(r *messaging.Round, sources []string) map[string]any {
	properties := map[string]any{}
	for _, name := range sources {
		field := map[string]any{"type": "string", "minLength": 1}
		if name == "attachment" {
			if paths := r.AttachmentNames(); paths != nil {
				field["enum"] = paths
			}
		}
		properties[name] = field
	}
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
}

// getMessageFormat 按格式名返回完整声明，或按用途分页发现目标扩展格式。
func getMessageFormat(r *messaging.Round, approve tools.Approval, arguments json.RawMessage) (string, error) {
	// 1. 区分按名称查详情与按用途发现扩展，拒绝混用参数和显式 null。
	var input struct {
		Type        *string  `json:"type"`
		Version     *uint32  `json:"version"`
		CombineWith []string `json:"combine_with"`
		Query       *string  `json:"query"`
		Cursor      *string  `json:"cursor"`
	}
	if err := httpapi.DecodeMessageArguments(arguments, &input); err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	_, hasType := fields["type"]
	_, hasQuery := fields["query"]
	_, hasCursor := fields["cursor"]
	_, hasCombination := fields["combine_with"]
	_, hasVersion := fields["version"]
	for _, value := range fields {
		if string(value) == "null" {
			return "", errcode.InvalidArgument.New("format arguments must be strings or arrays, not null")
		}
	}
	if hasType == hasQuery || hasType && hasCursor || hasQuery && (hasCombination || hasVersion) {
		return "", errcode.InvalidArgument.New("choose type/version/combine_with or query/cursor")
	}
	if input.Version != nil && *input.Version == 0 {
		return "", errcode.InvalidArgument.New("format version must be positive")
	}

	// 2. 授权后按查询方式读取本轮目标声明。
	if err := approve(tools.ConfirmSummary(string(arguments)), toolapi.ReadOnly, false); err != nil {
		return "", err
	}
	if input.Query != nil {
		return r.FindFormats(*input.Query, input.Cursor)
	}
	return r.DescribeFormat(*input.Type, input.Version, input.CombineWith)
}
