package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const (
	sendMessageToolName   = "send_message"
	messageFormatToolName = "get_message_format"
	messageFormatPageSize = 20 // 格式发现按用途分页，每页最多 20 个声明。
)

// messageCall 供交互与任务共用取消、翻译和显式发送；SendTo 保留原调用的父链。
type messageCall interface {
	context.Context
	T(string, ...any) string
	SendTo(string, message.Content, ...sendapi.Option) (*message.SendResult, error)
}

// messageRound 持有一轮的目标声明、输入附件和发送历史；交互发送沿用延续调用的身份。
type messageRound struct {
	context      messageCall
	conversation *sdk.ContinuationContext // 定时轮次为 nil。
	target       taskTarget
	scheduled    bool                           // 构造时由 conversation 是否为 nil 确定。
	description  *message.OutboundDescription   // 本轮开始时查询的目标声明。
	attachments  map[string]message.MediaSource // 借用当前输入的路径映射；定时轮次为 nil。
	history      []conversationEntry            // 按正文与富消息提交顺序追加；富消息保存文字摘要与回执。
}

// newMessageRound 读取目标格式并建立轮次；查询失败时返回已建立的轮次与原错。
func newMessageRound(c messageCall, target taskTarget, conversation *sdk.ContinuationContext, attachments map[string]message.MediaSource) (*messageRound, error) {
	r := &messageRound{context: c, conversation: conversation, target: target, scheduled: conversation == nil, attachments: attachments}
	var err error
	if r.scheduled {
		r.description, err = sendapi.DescribeMessage(c, target.session(), sendapi.Via(target.Instance))
	} else {
		r.description, err = conversation.DescribeMessage(target.session(), sendapi.Via(target.Instance))
	}
	return r, err
}

func (r *messageRound) addTools(catalog *toolCatalog) {
	catalog.addLocal(sendMessageOperation, roundTool{local: r.sendMessage, definition: provider.Tool{Name: sendMessageToolName, Description: r.sendDescription(), InputSchema: r.sendSchema()}})
	catalog.addLocal(messageFormatOperation, roundTool{local: r.getMessageFormat, definition: provider.Tool{Name: messageFormatToolName,
		Description: "Use type to get complete fields, limits, source options and a directly sendable example; add combine_with to inspect combination rules. Use query only to discover platform extensions by purpose, then request each chosen type. Follow next_cursor for more results.",
		InputSchema: json.RawMessage(`{"type":"object","oneOf":[{"properties":{"type":{"type":"string","minLength":1},"combine_with":{"type":"array","items":{"type":"string"}}},"required":["type"],"additionalProperties":false},{"properties":{"query":{"type":"string"},"cursor":{"type":"string"}},"required":["query"],"additionalProperties":false}]}`)}})
}

func (r *messageRound) sendDescription() string {
	var out strings.Builder
	out.WriteString("Send one logical rich message to the current target. For plain text, write directly in the response body; do not call this tool or wrap plain replies in text parts. text/markdown parts are only for arranging text alongside other formats. Do not repeat content already sent by send_message in the response body. If unsure about combinations, call get_message_format with type and combine_with first. Resend only parts explicitly marked resend_safe; when status is unknown, stop resending and tell the user the delivery result is unknown. No automatic send retry occurs. Standard format status for this target:")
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
	out.WriteString(" Request recursive forward fields, combination details and platform extension formats through get_message_format. Choose exactly one source listed for the format. attachment uses a labeled path present in this round. local_path uploads as media_ref, requires an interactive Core Admin and confirmation of the absolute path before reading; unknown media_ref support remains an attempt. The tool returns all physical delivery statuses and confirmed message_refs.")
	return out.String()
}

func (r *messageRound) sendSchema() json.RawMessage {
	// 1. 按格式与当前权限收窄媒体来源，只列常见字段。
	var sources []string
	var mediaRules []any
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
		mediaRules = append(mediaRules, map[string]any{
			"if":   map[string]any{"properties": map[string]any{"type": map[string]any{"const": format.Name}}, "required": []string{"type"}},
			"then": map[string]any{"properties": map[string]any{"source": r.messageSourceSchema(available)}, "required": []string{"source"}},
		})
	}
	properties := map[string]any{
		"type": map[string]any{"type": "string", "description": "Standard: text, markdown, image, video, voice, file, mention, quote, forward, buttons; or a declared format discovered with get_message_format."},
		"text": map[string]any{"type": "string"}, "entities": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "UTF-16 entities; get text format for complete fields."},
		"content": map[string]any{"type": "string"},
		"source":  r.messageSourceSchema(sources),
		"caption": map[string]any{"type": "string"}, "filename": map[string]any{"type": "string"}, "mime": map[string]any{"type": "string"},
		"user_id": map[string]any{"type": "string"}, "display": map[string]any{"type": "string"}, "message_ref": map[string]any{"type": "string"},
		"rows":    map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}}, "required": []string{"label"}, "additionalProperties": false}}},
		"nodes":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Get forward format for recursive node fields."},
		"version": map[string]any{"type": "integer", "minimum": 1}, "payload": map[string]any{},
	}

	// 2. 实体沿用 SDK 定义；递归节点和扩展详情由 get_message_format 按需提供。
	for _, format := range message.StandardFormats() {
		if format.Name == "text" {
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
	encoded, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{"parts": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object", "properties": properties, "required": []string{"type"}, "additionalProperties": false, "allOf": mediaRules}}}, "required": []string{"parts"}, "additionalProperties": false})
	return encoded
}

func isMediaFormat(name string) bool {
	return name == "image" || name == "video" || name == "voice" || name == "file"
}

// messageSources 将目标声明与本轮权限、附件相交；缺声明时保留可尝试来源并标记未知。
func (r *messageRound) messageSources(format message.MessageFormat) ([]string, bool) {
	unknown := isMediaFormat(format.Name) && len(format.Sources) == 0
	available := map[string]bool{}
	for _, name := range format.Sources {
		source := string(name)
		if source == "incoming" {
			source = "attachment"
		}
		available[source] = true
	}
	if unknown {
		for _, name := range []string{"https_url", "media_ref", "attachment"} {
			available[name] = true
		}
	}
	available["attachment"] = available["attachment"] && !r.scheduled && len(r.attachments) > 0
	available["local_path"] = isMediaFormat(format.Name) && available["media_ref"] && !r.scheduled && r.conversation.User() != "" && r.conversation.Has(permissionapi.Admin)
	sources := []string{}
	if format.Status == message.SupportUnsupported {
		return sources, false
	}
	for _, name := range []string{"https_url", "media_ref", "attachment", "local_path"} {
		if available[name] {
			sources = append(sources, name)
		}
	}
	return sources, unknown
}

func (r *messageRound) messageSourceSchema(sources []string) map[string]any {
	properties := map[string]any{}
	for _, name := range sources {
		field := map[string]any{"type": "string", "minLength": 1}
		if name == "attachment" {
			paths := make([]string, 0, len(r.attachments))
			for path := range r.attachments {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			field["enum"] = paths
		}
		properties[name] = field
	}
	return map[string]any{"type": "object", "properties": properties, "minProperties": 1, "maxProperties": 1, "additionalProperties": false}
}

func decodeMessageArguments(raw json.RawMessage, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return errcode.InvalidArgument.New(err.Error())
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errcode.InvalidArgument.New("expected one JSON object")
	}
	return nil
}

func messageJSON(value any) string {
	encoded, err := json.Marshal(value)
	return toolResult(string(encoded), err)
}

func (r *messageRound) getMessageFormat(arguments json.RawMessage) (string, error) {
	// 1. 区分按名称查详情与按用途发现扩展，拒绝混用参数和显式 null。
	var input struct {
		Type        *string   `json:"type"`
		CombineWith *[]string `json:"combine_with"`
		Query       *string   `json:"query"`
		Cursor      *string   `json:"cursor"`
	}
	if err := decodeMessageArguments(arguments, &input); err != nil {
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
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return "", errcode.InvalidArgument.New("format arguments must be strings or arrays, not null")
		}
	}
	if hasType == hasQuery || hasType && hasCursor || hasQuery && hasCombination {
		return "", errcode.InvalidArgument.New("choose type/combine_with or query/cursor")
	}
	if err := toolapi.Confirm(r.context, messageFormatOperation, confirmSummary(string(arguments)), toolapi.ReadOnly); err != nil {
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
		entries := make([]map[string]string, 0)
		end := min(offset+messageFormatPageSize, len(matches))
		for _, format := range matches[offset:end] {
			entries = append(entries, map[string]string{"name": format.Name, "description": format.Description})
		}
		result := map[string]any{"formats": entries}
		if end < len(matches) {
			result["next_cursor"] = strconv.Itoa(end)
		}
		return messageJSON(result), nil
	}

	// 3. 名称查询返回全部声明版本，并附上涉及所选格式的组合规则。
	formats := []map[string]any{}
	for _, format := range r.description.Formats {
		if format.Name == *input.Type {
			formats = append(formats, r.agentFormat(format, false))
		}
	}
	for _, format := range r.description.Extensions {
		if format.Name == *input.Type {
			formats = append(formats, r.agentFormat(format, true))
		}
	}
	if len(formats) == 0 {
		return "", errcode.InvalidArgument.New("unknown format; use get_message_format with query to discover declared extensions")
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
	return messageJSON(map[string]any{"formats": formats, "combinations": rules}), nil
}

func (r *messageRound) agentFormat(format message.MessageFormat, extension bool) map[string]any {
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
