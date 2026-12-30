package messaging

import (
	"context"
	"encoding/json"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

const messageFormatPageSize = 20 // 格式发现按用途分页，每页最多 20 个声明。

// BackgroundCall 提供本轮调用上下文、翻译、配置与显式目标发送。
type BackgroundCall interface {
	context.Context
	Config() config.Config
	T(string, ...any) string
	SendTo(string, message.Content, ...sendapi.Options) (*message.SendResult, error)
}

// Round 固定目标格式与本轮附件，按投递顺序保存正文、富消息及工具活动记录。
type Round struct {
	targets        map[string]bool // 已核实的句柄，false 表示已撤回或本轮操作结果未知。
	SendError      error           // 富消息工具向模型返回结构化回执，轮次另保留原始投递错误。
	OnConfirmation func(bool)      // 本地路径强制确认的开始与结束。
	ToolCalls      []agentmemory.ToolCallRecord
	OnDelivery     func(turnapi.Delivery) // OnDelivery 按发送顺序报告尝试的内容和完整回执，独立于历史是否写入。

	context                BackgroundCall
	reader                 InputReader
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
func (reader InputReader) NewMessageRound(c BackgroundCall, target Target, conversation *sdk.ContinuationContext, attachments map[string]message.MediaSource) (*Round, error) {
	r := &Round{context: c, reader: reader, conversation: conversation, target: target, scheduled: conversation == nil || conversation.Event() == nil, attachments: attachments}
	var err error
	if conversation == nil {
		r.description, err = sendapi.MessageFormats(c, target.SID)
	} else {
		if !r.scheduled {
			r.accountID = conversation.Event().AccountID
		}
		r.description, err = conversation.MessageFormats(target.SID)
	}
	return r, err
}

// Formats 返回本轮目标声明的标准格式，调用方只读。
func (r *Round) Formats() []message.Format { return r.description.Formats }

// AddAttachments 合并追加输入中已授权的媒体引用。
func (r *Round) AddAttachments(attachments map[string]message.MediaSource) {
	maps.Copy(r.attachments, attachments)
}

// IsMediaFormat 识别需要媒体来源的标准图片、视频、语音和文件格式。
func IsMediaFormat(name string) bool {
	switch message.StandardFormat(name) {
	case message.StandardImage, message.StandardVideo, message.StandardVoice, message.StandardFile:
		return true
	}
	return false
}

// SupportedSources 用目标能力和权限生成稳定的工具声明，附件引用在发送时校验。
func (r *Round) SupportedSources(format message.Format) ([]string, bool) {
	return r.messageSources(format, true)
}

// messageSources 查询具体格式时仅展示当前已有的附件或可生成的图片。
func (r *Round) messageSources(format message.Format, declare bool) ([]string, bool) {
	unknown := IsMediaFormat(format.Name) && len(format.Sources) == 0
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
	available["attachment"] = available["attachment"] && (declare || len(r.attachments) > 0) || format.Name == string(message.StandardImage) && available[string(message.SourceMediaRef)] && r.renderReady
	available["local_path"] = IsMediaFormat(format.Name) && available[string(message.SourceMediaRef)] && !r.scheduled && r.conversation.User() != "" && r.conversation.Has(permissionapi.Admin)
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

// MessageJSON 编码完整工具结果，编码失败时保留原因并返回标准错误文本。
func MessageJSON(value any) string {
	encoded, err := json.Marshal(value)
	return agenttools.ToolResult(string(encoded), err)
}

// FindFormats 按用途检索扩展格式，游标表示匹配结果中的从零开始偏移。
func (r *Round) FindFormats(query string, cursor *string) (string, error) {
	matches := []message.Format{}
	query = strings.ToLower(query)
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
	if cursor != nil {
		var err error
		offset, err = strconv.Atoi(*cursor)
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

// DescribeFormat 返回指定格式的声明版本和组合规则，记录本轮查看过的扩展。
func (r *Round) DescribeFormat(name string, version *uint32, combineWith []string) (string, error) {
	formats := []map[string]any{}
	var inspected []message.Format
	for _, format := range r.description.Formats {
		if format.Name == name && (version == nil || format.Version == *version) {
			formats = append(formats, r.agentFormat(format, false))
		}
	}
	for _, format := range r.description.Extensions {
		if format.Name == name && (version == nil || format.Version == *version) {
			formats = append(formats, r.agentFormat(format, true))
			inspected = append(inspected, format)
		}
	}
	if len(formats) == 0 {
		return "", errcode.InvalidArgument.New("unknown format; use GetMessageFormat with query to discover declared extensions")
	}
	names := map[string]bool{name: true}
	for _, other := range combineWith {
		names[other] = true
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
func (r *Round) agentFormat(format message.Format, extension bool) map[string]any {
	sources, unknown := r.messageSources(format, false)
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
	if IsMediaFormat(format.Name) {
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
