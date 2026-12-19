package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

const (
	// SendMessageToolName 固定模型可见的富消息发送工具名称。
	SendMessageToolName   = "SendMessage"
	messageFormatToolName = "GetMessageFormat"
	messageFormatPageSize = 20 // 格式发现按用途分页，每页最多 20 个声明。
)

// BackgroundCall 提供本轮调用上下文、翻译、配置与显式目标发送。
type BackgroundCall interface {
	context.Context
	Config() config.Config
	T(string, ...any) string
	SendTo(string, message.Content, ...sendapi.Options) (*message.SendResult, error)
}

// Round 固定目标格式与本轮附件，按投递顺序保存正文、富消息及工具活动记录。
type Round struct {
	OnConfirmation func(bool) // 本地路径强制确认的开始与结束。
	ToolCalls      []agentmemory.ToolCallRecord
	OnDelivery     func(agentapi.TurnDelivery) // OnDelivery 按发送顺序报告尝试的内容和完整回执，独立于历史是否写入。

	context                BackgroundCall
	conversation           *sdk.ContinuationContext // 仅定时任务为 nil，服务延续没有入站事件。
	target                 Target
	accountID              string                         // 当前交互事件所属实例的机器人平台账号；定时轮次没有入站事件。
	scheduled              bool                           // 无入站事件时按显式目标投递，禁用本地路径。
	description            *message.OutboundDescription   // 本轮开始时查询的目标声明。
	attachments            map[string]message.MediaSource // 本轮输入与渲染结果共用的引用空间。
	renderReady            bool                           // 发送声明允许引用尚未生成的图片。
	retainedFormats        map[agentmemory.FormatReference]bool
	inspectedFormats       map[agentmemory.FormatReference]bool
	reuseFormatDefinitions bool
	History                []agentmemory.Entry // 按正文与富消息提交顺序追加；富消息保存文字摘要与回执。
}

// NewMessageRound 查询当前目标的格式声明，固定本轮发送权限与可用输入附件。
func NewMessageRound(c BackgroundCall, target Target, conversation *sdk.ContinuationContext, attachments map[string]message.MediaSource) (*Round, error) {
	r := &Round{context: c, conversation: conversation, target: target, scheduled: conversation == nil || conversation.Event() == nil, attachments: attachments}
	var err error
	if conversation == nil {
		r.description, err = sendapi.GetMessageFormats(c, target.SID)
	} else {
		if !r.scheduled {
			r.accountID = conversation.Event().AccountID
		}
		r.description, err = conversation.GetMessageFormats(target.SID)
	}
	return r, err
}

// AddTools 为当前目标登记消息、格式与图片工具，并应用当前操作策略。
func (r *Round) AddTools(catalog *agenttools.Catalog) {
	r.addImageTools(catalog)
	r.enableFormatRestoration(catalog.Policy(agenttools.MessageFormatOperation))
	catalog.AddLocal(agenttools.SendMessageOperation, agenttools.Tool{Local: r.sendMessage, Definition: provider.Tool{Name: SendMessageToolName, Description: r.sendDescription(), InputSchema: r.sendSchema()}})
	catalog.AddLocal(agenttools.MessageFormatOperation, agenttools.Tool{Local: r.getMessageFormat, Definition: provider.Tool{Name: messageFormatToolName,
		Description: "Inspect message formats supported by this target. Set type (and optionally version) for complete fields, limits and a sendable example; add combine_with for combination rules. Use query and cursor to discover platform extensions by purpose.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"type":{"type":"string"},"version":{"type":"integer","minimum":1},"combine_with":{"type":"array","items":{"type":"string"}},"query":{"type":"string"},"cursor":{"type":"string"}},"additionalProperties":false}`)}})
}

// AddAttachments 扩充当前轮次的附件枚举，仅刷新仍在允许列表中的发送工具。
func (r *Round) AddAttachments(catalog *agenttools.Catalog, attachments map[string]message.MediaSource) {
	if len(attachments) == 0 {
		return
	}
	maps.Copy(r.attachments, attachments)
	for i, definition := range catalog.Definitions {
		if definition.Name == SendMessageToolName {
			definition.InputSchema = r.sendSchema()
			definition.Description = r.sendDescription()
			catalog.Definitions[i] = definition
			tool := catalog.ByName[definition.Name]
			tool.Definition = definition
			catalog.ByName[definition.Name] = tool
			return
		}
	}
}

// sendDescription 说明目标支持状态、富消息用途及投递回执的处理要求。
func (r *Round) sendDescription() string {
	var out strings.Builder
	out.WriteString("Send a rich message with media, buttons, quotes or forwards. Write ordinary multiline plain text directly in the response body using actual newline characters (\\n); do not split plain replies into multiple text parts with this tool. Adjacent text parts concatenate inline on the platform; put any needed newline inside one text part. Use text or markdown parts only alongside rich content. Do not repeat sent content in the response body. Call GetMessageFormat to check fields and combinations. Resend only parts marked resend_safe; if delivery status is unknown, tell the user and stop resending. Standard format status for this target:")
	for _, format := range r.description.Formats {
		fmt.Fprintf(&out, " %s=%s", format.Name, format.Status)
		if isMediaFormat(format.Name) {
			sources, unknown := r.messageSources(format)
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
func (r *Round) sendSchema() json.RawMessage {
	// 1. 按格式与当前权限收窄媒体来源，只列常见字段。
	var sources []string
	for _, format := range r.description.Formats {
		if !isMediaFormat(format.Name) {
			continue
		}
		available, _ := r.messageSources(format)
		for _, name := range available {
			if !slices.Contains(sources, name) {
				sources = append(sources, name)
			}
		}
	}
	properties := map[string]any{
		"type": map[string]any{"type": "string", "description": "Standard: text, markdown, image, video, voice, file, mention, quote, forward, buttons; or a declared format discovered with GetMessageFormat."},
		"text": map[string]any{"type": "string"}, "entities": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "UTF-16 entities; get text format for complete fields."},
		"content": map[string]any{"type": "string"},
		"source":  r.messageSourceSchema(sources),
		"caption": map[string]any{"type": "string"}, "filename": map[string]any{"type": "string"}, "mime": map[string]any{"type": "string"},
		"user_id": map[string]any{"type": "string"}, "display": map[string]any{"type": "string"}, "message_ref": map[string]any{"type": "string"},
		"rows":    map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}}, "required": []string{"label"}, "additionalProperties": false}}},
		"nodes":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Get forward format for recursive node fields."},
		"version": map[string]any{"type": "integer", "minimum": 1}, "payload": map[string]any{},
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
	encoded, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{"parts": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object", "properties": properties, "required": []string{"type"}, "additionalProperties": false}}}, "required": []string{"parts"}, "additionalProperties": false})
	return encoded
}

// isMediaFormat 识别需要媒体来源的标准图片、视频、语音和文件格式。
func isMediaFormat(name string) bool {
	switch message.StandardFormat(name) {
	case message.StandardImage, message.StandardVideo, message.StandardVoice, message.StandardFile:
		return true
	}
	return false
}

// messageSources 将目标媒体声明与当前身份、附件相交，保留未知来源的明确状态。
func (r *Round) messageSources(format message.MessageFormat) ([]string, bool) {
	unknown := isMediaFormat(format.Name) && len(format.Sources) == 0
	available := map[string]bool{}
	for _, name := range format.Sources {
		source := string(name)
		if name == message.SourceIncoming {
			source = "attachment"
		}
		available[source] = true
	}
	if unknown {
		for _, name := range []string{string(message.SourceHTTPSURL), string(message.SourceMediaRef), "attachment"} {
			available[name] = true
		}
	}
	available["attachment"] = available["attachment"] && len(r.attachments) > 0 || format.Name == string(message.StandardImage) && available[string(message.SourceMediaRef)] && r.renderReady
	available["local_path"] = isMediaFormat(format.Name) && available[string(message.SourceMediaRef)] && !r.scheduled && r.conversation.User() != "" && r.conversation.Has(permissionapi.Admin)
	sources := []string{}
	if format.Status == message.SupportUnsupported {
		return sources, false
	}
	for _, name := range []string{string(message.SourceHTTPSURL), string(message.SourceMediaRef), "attachment", "local_path"} {
		if available[name] {
			sources = append(sources, name)
		}
	}
	return sources, unknown
}

// messageSourceSchema 列出当前轮次可用的媒体来源，附件字段包含可引用的输入路径。
func (r *Round) messageSourceSchema(sources []string) map[string]any {
	properties := map[string]any{}
	for _, name := range sources {
		field := map[string]any{"type": "string", "minLength": 1}
		if name == "attachment" && !r.renderReady {
			paths := make([]string, 0, len(r.attachments))
			for path := range r.attachments {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			field["enum"] = paths
		}
		properties[name] = field
	}
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
}

// MessageJSON 编码完整工具结果，编码失败时保留原因并返回标准错误文本。
func MessageJSON(value any) string {
	encoded, err := json.Marshal(value)
	return agenttools.ToolResult(string(encoded), err)
}

// getMessageFormat 按格式名返回完整声明，或按用途分页发现目标扩展格式。
func (r *Round) getMessageFormat(approve agenttools.Approval, arguments json.RawMessage) (string, error) {
	// 1. 区分按名称查详情与按用途发现扩展，拒绝混用参数和显式 null。
	var input struct {
		Type        *string   `json:"type"`
		Version     *uint32   `json:"version"`
		CombineWith *[]string `json:"combine_with"`
		Query       *string   `json:"query"`
		Cursor      *string   `json:"cursor"`
	}
	if err := agenthttpapi.DecodeMessageArguments(arguments, &input); err != nil {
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
		if bytes.Equal(bytes.TrimSpace(value), []byte(jsonNull)) {
			return "", errcode.InvalidArgument.New("format arguments must be strings or arrays, not null")
		}
	}
	if hasType == hasQuery || hasType && hasCursor || hasQuery && (hasCombination || hasVersion) {
		return "", errcode.InvalidArgument.New("choose type/version/combine_with or query/cursor")
	}
	if input.Version != nil && *input.Version == 0 {
		return "", errcode.InvalidArgument.New("format version must be positive")
	}
	if err := approve(agenttools.ConfirmSummary(string(arguments)), toolapi.ReadOnly, false); err != nil {
		return "", err
	}
	if input.Query != nil {
		// 2. 用途查询按名称、版本排序，游标表示匹配结果中的从零开始偏移。
		matches := []message.MessageFormat{}
		query := strings.ToLower(*input.Query)
		for _, format := range r.description.Extensions {
			if strings.Contains(strings.ToLower(format.Name), query) || strings.Contains(strings.ToLower(format.Description), query) {
				matches = append(matches, format)
			}
		}
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].Name == matches[j].Name {
				return matches[i].Version < matches[j].Version
			}
			return matches[i].Name < matches[j].Name
		})
		offset := 0
		if input.Cursor != nil {
			var err error
			offset, err = strconv.Atoi(*input.Cursor)
			if err != nil || offset < 0 || offset > len(matches) {
				return "", errcode.InvalidArgument.New("invalid format cursor")
			}
		}
		entries := make([]map[string]any, 0)
		end := min(offset+messageFormatPageSize, len(matches))
		for _, format := range matches[offset:end] {
			entries = append(entries, map[string]any{"name": format.Name, "version": format.Version, "description": format.Description})
		}
		result := map[string]any{"formats": entries}
		if end < len(matches) {
			result["next_cursor"] = strconv.Itoa(end)
		}
		return MessageJSON(result), nil
	}

	// 3. 名称查询返回全部声明版本，并附上涉及所选格式的组合规则。
	formats := []map[string]any{}
	var inspected []message.MessageFormat
	for _, format := range r.description.Formats {
		if format.Name == *input.Type && (input.Version == nil || format.Version == *input.Version) {
			formats = append(formats, r.agentFormat(format, false))
		}
	}
	for _, format := range r.description.Extensions {
		if format.Name == *input.Type && (input.Version == nil || format.Version == *input.Version) {
			formats = append(formats, r.agentFormat(format, true))
			inspected = append(inspected, format)
		}
	}
	if len(formats) == 0 {
		return "", errcode.InvalidArgument.New("unknown format; use GetMessageFormat with query to discover declared extensions")
	}
	names := map[string]bool{*input.Type: true}
	if input.CombineWith != nil {
		for _, name := range *input.CombineWith {
			names[name] = true
		}
	}
	rules := []message.CombinationRule{}
	for _, rule := range r.description.Combinations {
		for _, name := range rule.Formats {
			if names[name] {
				rules = append(rules, rule)
				break
			}
		}
	}
	return r.formatResult(formats, rules, inspected)
}

// agentFormat 生成面向模型的格式视图，保留限额、示例、来源和组合所需字段。
func (r *Round) agentFormat(format message.MessageFormat, extension bool) map[string]any {
	sources, unknown := r.messageSources(format)
	if extension && len(format.ExampleJSON) > 0 {
		format.ExampleJSON, _ = json.Marshal(map[string]any{"parts": []any{map[string]any{"type": format.Name, "version": format.Version, "payload": format.ExampleJSON}}})
	}
	view := map[string]any{"name": format.Name, "version": format.Version, "status": format.Status, "description": format.Description}
	if len(format.SchemaJSON) > 0 {
		view["schema_json"] = format.SchemaJSON
	}
	if len(format.ExampleJSON) > 0 {
		view["example_json"] = format.ExampleJSON
	}
	if isMediaFormat(format.Name) {
		view["sources_known"] = !unknown
		view["sources"] = sources
	} else if len(sources) > 0 {
		view["sources"] = sources
	}
	if format.AdapterID != "" {
		view["adapter_id"] = format.AdapterID
	}
	for name, limit := range map[string]*message.TextLimit{"text_limit": format.TextLimit, "button_label_limit": format.ButtonLabelLimit} {
		if limit != nil {
			view[name] = map[string]any{"max": limit.Max, "unit": limit.Unit}
		}
	}
	return view
}
