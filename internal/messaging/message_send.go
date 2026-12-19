package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	contractmessage "github.com/AlonaBot/AlonaBot/contracts/message"
	"github.com/AlonaBot/AlonaBot/sdk/button"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentprovider "github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// 消息工具使用的 JSON 空值与 URL 协议。
const (
	jsonNull         = "null"
	schemeHTTPS      = "https"
	selfMentionError = "cannot mention the bot itself; omit the mention or use another user's platform ID"
)

// 发送回执中可写入聊天历史的两种整体状态。
const (
	receiptAccepted = "accepted"
	receiptUnknown  = "unknown"
	receiptPartial  = "partial"
)

// AgentChoice 固定 Agent 选项按钮的动作标识。
var AgentChoice = button.Button[string]("agent.choice")

// messagePart 承接消息工具的单个片段，Type 决定允许提交的字段。
type messagePart struct {
	Type       string            `json:"type"` // 标准格式名或当前目标已声明的扩展名。
	Text       string            `json:"text"`
	Entities   []messageEntity   `json:"entities"`
	Content    string            `json:"content"`     // markdown 正文；text 使用 Text。
	Source     map[string]string `json:"source"`      // 媒体恰选一种来源；local_path 在确认前只登记路径。
	Caption    string            `json:"caption"`     // 媒体的可选说明。
	Filename   string            `json:"filename"`    // file 的无路径展示名。
	MIME       string            `json:"mime"`        // file 的可选 MIME 元数据。
	UserID     string            `json:"user_id"`     // mention 的平台用户 ID。
	Display    string            `json:"display"`     // mention 的可选展示文本；空时由平台选择。
	MessageRef string            `json:"message_ref"` // quote 的完整句柄，要求同会话、同实例。
	Nodes      []messageNode     `json:"nodes"`
	Rows       [][]messageButton `json:"rows"`
	Version    uint32            `json:"version"` // 扩展的声明版本。
	Payload    json.RawMessage   `json:"payload"` // 扩展原始载荷，交 Core 按声明的 Schema 校验。
}

// messageEntity 承接 text 的实体参数，偏移和长度均以 UTF-16 码元计量。
type messageEntity struct {
	Type     message.EntityType `json:"type"`
	Offset   *uint32            `json:"offset_utf16"`     // nil 表示缺失或 null；0 为合法起始偏移。
	Length   uint32             `json:"length_utf16"`     // 必须为正数。
	URL      string             `json:"url"`              // EntityTextLink 使用。
	Language string             `json:"language"`         // EntityPre 的可选语言。
	UserID   string             `json:"external_user_id"` // EntityTextMention 使用的平台用户 ID。
}

// messageNode 仅接受 Parts 或 MessageRef 之一，两种节点可在转发中混排。
type messageNode struct {
	Parts      []json.RawMessage `json:"parts"`
	MessageRef string            `json:"message_ref"`
}

// messageButton 通过 URL 是否存在区分链接与选项；选项只提交可见 Label。
type messageButton struct {
	Label string  `json:"label"`
	URL   *string `json:"url"` // 省略时生成选项按钮；存在时生成链接按钮。
}

// Receipt 保留一条逻辑消息的完整物理投递状态、失败和已确认句柄。
type Receipt struct {
	Confirmed []string          `json:"-"` // SDK 汇总去重的已确认句柄，包括无法还原物理片段的部分成功。
	Status    string            `json:"status"`
	Parts     []messageDelivery `json:"parts"` // SDK 未返回结果时为空。
	Error     string            `json:"error,omitempty"`
}

// Accepted 判断投递回执是否记录为全部接受。
func (r Receipt) Accepted() bool { return r.Status == receiptAccepted }

// messageDelivery 记录一次物理投递，片段下标沿用 SDK 回执。
type messageDelivery struct {
	Index             uint32   `json:"part_index"` // 物理投递的从零开始的序号。
	Segments          []uint32 `json:"segments"`   // 从零开始；富消息发送时对应原始 parts，可一次覆盖多项。
	Status            string   `json:"status"`
	MessageReferences []string `json:"message_refs"`              // 仅包含平台确认返回 ID 后构造的完整句柄。
	IDsUnavailable    bool     `json:"ids_unavailable,omitempty"` // 平台声明 ID 不可用，或 accepted 却没有返回 ID。
	Error             string   `json:"error,omitempty"`
	ResendSafe        bool     `json:"resend_safe,omitempty"` // 仅明确拒绝或尚未尝试的投递可补发。
}

// sendMessage 校验并提交一条富消息，保留各物理投递状态、回执及已发送历史。
func (r *Round) sendMessage(approve agenttools.Approval, arguments json.RawMessage) (string, error) {
	// 1. 解析片段，核对引用目标与本地路径权限；确认前只登记路径。
	var input struct {
		Parts []json.RawMessage `json:"parts"`
	}
	if err := agenthttpapi.DecodeMessageArguments(arguments, &input); err != nil {
		return "", err
	}
	paths := []string{}
	uploads := map[string]message.MediaSource{}
	chain, parts, err := r.messageChain(input.Parts, uploads, &paths)
	if err != nil {
		return "", err
	}
	confirmation := r.context.T("agent.send_message.confirm", "target", r.target.SID)
	for _, path := range paths {
		confirmation += "\n" + path
	}
	if len(confirmation) > agenttools.ToolSummaryBytes {
		return "", errcode.InvalidArgument.Errorf("message confirmation exceeds %d bytes; full paths and target must fit", agenttools.ToolSummaryBytes)
	}
	if len(paths) > 0 && r.OnConfirmation != nil {
		r.OnConfirmation(true)
	}
	err = approve(confirmation, toolapi.Write, len(paths) > 0)
	if len(paths) > 0 && r.OnConfirmation != nil {
		r.OnConfirmation(false)
	}
	if err != nil {
		return "", err
	}

	// 2. 管理员确认全部路径后统一上传；上传失败保留具体路径和错误链。
	for _, path := range paths {
		if err := r.context.Err(); err != nil {
			return "", err
		}
		source, err := uploadMessageFile(r.context, path)
		if err != nil {
			return "", err
		}
		uploads[path] = source
	}
	if len(paths) > 0 {
		chain, _, err = r.messageChain(input.Parts, uploads, new([]string))
		if err != nil {
			return "", err
		}
	}

	// 3. 由 Core 检查并投递；交互消息保留回复配置，两种路径都保留片段下标。
	var result *message.SendResult
	if r.scheduled {
		result, err = r.context.SendTo(r.target.SID, chain, sendapi.Options{KeepSegmentIndexes: true})
	} else {
		result, err = r.conversation.Send(chain, sendapi.Options{KeepSegmentIndexes: true, ReplyConfig: true})
	}
	receipt := SendReceipt(result, err)
	summary := parts.summary()
	delivery := SentDelivery(summary, result, err)
	if receipt.Status == receiptPartial {
		selected, _ := parts.accepted(receipt)
		if len(selected) > 0 {
			delivery.Accepted = selected.summary()
		}
	}
	r.OnDelivery(delivery)
	if r.scheduled && r.conversation != nil {
		// 服务延续无入站事件，聊天历史只保留已确认的片段，完整回执仍交给工具和订阅者。
		r.recordRich(parts, receipt)
	} else {
		var refs []string
		if result != nil {
			refs = result.Refs()
		}
		r.History = append(r.History, agentmemory.Entry{Role: agentprovider.RoleAssistant, Category: "rich", References: refs, Content: summary + "\n" + MessageJSON(receipt)})
	}
	// 投递错误已完整写入结构化回执，工具结果保持可直接解析的 JSON。
	return MessageJSON(receipt), nil
}

// uploadMessageFile 读取并上传已获确认的本地文件，合并上传与关闭错误。
func uploadMessageFile(c context.Context, path string) (message.MediaSource, error) {
	file, err := os.Open(path)
	if err != nil {
		return message.MediaSource{}, fmt.Errorf("open message file %q: %w", path, err)
	}
	ref, uploadError := media.Upload(c, file, "")
	if err := errors.Join(uploadError, file.Close()); err != nil {
		return message.MediaSource{}, fmt.Errorf("upload message file %q: %w", path, err)
	}
	return ref.Source(), nil
}

// deliveryParts 按原始片段下标保存摘要，供部分投递时按物理回执筛选。
type deliveryParts []struct {
	format string
	text   string
}

// summary 保留格式标签，相邻文本沿用平台的行内拼接规则。
func (parts deliveryParts) summary() string {
	var summary strings.Builder
	for i, part := range parts {
		if i > 0 {
			if part.format == string(message.StandardText) && parts[i-1].format == part.format {
				summary.WriteString(part.text)
				continue
			}
			summary.WriteByte('\n')
		}
		fmt.Fprintf(&summary, "[%s] %s", part.format, part.text)
	}
	return strings.TrimSuffix(summary.String(), "\n")
}

// messageChain 按输入顺序构造消息链与各片段的可读摘要。
func (r *Round) messageChain(parts []json.RawMessage, uploads map[string]message.MediaSource, paths *[]string) (message.Chain, deliveryParts, error) {
	if len(parts) == 0 {
		return nil, nil, errcode.InvalidArgument.New("parts must be non-empty")
	}
	var chain message.Chain
	summaries := make(deliveryParts, len(parts))
	for index, raw := range parts {
		var part messagePart
		if err := agenthttpapi.DecodeMessageArguments(raw, &part); err != nil {
			return nil, nil, fmt.Errorf("parts[%d]: %w", index, err)
		}
		segment, description, err := r.messageSegment(part, raw, uploads, paths)
		if err != nil {
			return nil, nil, fmt.Errorf("parts[%d]: %w", index, err)
		}
		chain = append(chain, segment)
		summaries[index].format, summaries[index].text = part.Type, description
	}
	return chain, summaries, nil
}

// messageSegment 校验单个外部消息片段的字段与目标支持状态，构造对应 SDK 片段及可读摘要。
func (r *Round) messageSegment(part messagePart, raw json.RawMessage, uploads map[string]message.MediaSource, paths *[]string) (message.Segment, string, error) {
	// 1. 按实际 type 核对外部字段与空值，再检查目标明确声明的不支持项。
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, "", err
	}
	standardFormat := message.StandardFormat(part.Type)
	allowed := map[message.StandardFormat]string{
		message.StandardText:     "text entities",
		message.StandardMarkdown: "content",
		message.StandardImage:    "source caption",
		message.StandardVideo:    "source caption",
		message.StandardVoice:    "source caption",
		message.StandardFile:     "source caption filename mime",
		message.StandardMention:  "user_id display",
		message.StandardQuote:    "message_ref",
		message.StandardForward:  "nodes",
		message.StandardButtons:  "rows",
	}
	fieldNames, standard := allowed[standardFormat]
	if !standard {
		fieldNames = "version payload"
	}
	for field := range fields {
		if field != "type" && !strings.Contains(" "+fieldNames+" ", " "+field+" ") {
			return nil, "", errcode.InvalidArgument.Errorf("field %q is invalid for %s", field, part.Type)
		}
		if field != "payload" && bytes.Equal(bytes.TrimSpace(fields[field]), []byte(jsonNull)) {
			return nil, "", errcode.InvalidArgument.Errorf("field %q must not be null", field)
		}
	}
	for _, format := range r.description.Formats {
		if format.Name == part.Type && format.Status == message.SupportUnsupported {
			return nil, "", errcode.InvalidArgument.Errorf("format %s is unsupported; consult GetMessageFormat", part.Type)
		}
	}

	// 2. 转换标准片段或声明的扩展；递归节点沿用同一附件和待确认路径集合。
	switch standardFormat {
	case message.StandardText:
		if part.Text == "" {
			return nil, "", errcode.InvalidArgument.New("text is required")
		}
		entities := []message.TextEntity{}
		for index, entity := range part.Entities {
			if entity.Offset == nil || entity.Length == 0 {
				return nil, "", errcode.InvalidArgument.New("entities require offset_utf16 and positive length_utf16")
			}
			if entity.Type < message.EntityBold || entity.Type > message.EntityTextMention {
				return nil, "", errcode.InvalidArgument.Errorf("unknown text entity %d", entity.Type)
			}
			if entity.Type == message.EntityTextMention && r.accountID != "" && entity.UserID == r.accountID {
				return nil, "", errcode.InvalidArgument.Errorf("entities[%d].external_user_id: %s", index, selfMentionError)
			}
			entities = append(entities, message.TextEntity{Type: entity.Type, OffsetUTF16: *entity.Offset, LengthUTF16: entity.Length, URL: entity.URL, Language: entity.Language, ExternalUserID: entity.UserID})
		}
		return message.TextSegment{Text: part.Text, Entities: entities}, part.Text, nil
	case message.StandardMarkdown:
		if part.Content == "" {
			return nil, "", errcode.InvalidArgument.New("content is required")
		}
		return message.Markdown(part.Content), part.Content, nil
	case message.StandardImage, message.StandardVideo, message.StandardVoice, message.StandardFile:
		source, err := r.messageSource(part.Source, uploads, paths)
		if err != nil {
			return nil, "", err
		}
		switch standardFormat {
		case message.StandardImage:
			return message.ImageSegment{Source: source, Caption: part.Caption}, part.Caption, nil
		case message.StandardVideo:
			return message.VideoSegment{Source: source, Caption: part.Caption}, part.Caption, nil
		case message.StandardVoice:
			return message.VoiceSegment{Source: source, Caption: part.Caption}, part.Caption, nil
		default:
			return message.FileSegment{Source: source, Caption: part.Caption, Filename: part.Filename, MIME: part.MIME}, part.Filename + " " + part.Caption, nil
		}
	case message.StandardMention:
		if part.UserID == "" {
			return nil, "", errcode.InvalidArgument.New("user_id is required")
		}
		if part.UserID == r.accountID {
			return nil, "", errcode.InvalidArgument.New(selfMentionError)
		}
		return message.MentionSegment{ExternalUserID: part.UserID, Display: part.Display}, part.Display + " " + part.UserID, nil
	case message.StandardQuote:
		if _, err := r.messageReference(part.MessageRef); err != nil {
			return nil, "", err
		}
		return message.Quote(part.MessageRef), part.MessageRef, nil
	case message.StandardForward:
		if len(part.Nodes) == 0 {
			return nil, "", errcode.InvalidArgument.New("nodes must be non-empty")
		}
		nodes := []message.ForwardItem{}
		var summaries []string
		var nodeFields []map[string]json.RawMessage
		if err := json.Unmarshal(fields["nodes"], &nodeFields); err != nil {
			return nil, "", errcode.InvalidArgument.New(err.Error())
		}
		for index, node := range part.Nodes {
			if len(nodeFields[index]) != 1 || (node.Parts != nil) == (node.MessageRef != "") {
				return nil, "", errcode.InvalidArgument.Errorf("nodes[%d] requires exactly one of parts or message_ref", index)
			}
			if node.MessageRef != "" {
				id, err := r.messageReference(node.MessageRef)
				if err != nil {
					return nil, "", err
				}
				nodes = append(nodes, message.ForwardItem{PlatformMessageID: id})
				summaries = append(summaries, node.MessageRef)
			} else {
				chain, summary, err := r.messageChain(node.Parts, uploads, paths)
				if err != nil {
					return nil, "", fmt.Errorf("nodes[%d]: %w", index, err)
				}
				nodes = append(nodes, message.ForwardItem{Chain: chain})
				summaries = append(summaries, summary.summary())
			}
		}
		return message.Forward(nodes...), strings.Join(summaries, "\n"), nil
	case message.StandardButtons:
		if len(part.Rows) == 0 {
			return nil, "", errcode.InvalidArgument.New("button rows must be non-empty")
		}
		rows := [][]message.Button{}
		var labels []string
		var buttonFields [][]map[string]json.RawMessage
		if err := json.Unmarshal(fields["rows"], &buttonFields); err != nil {
			return nil, "", errcode.InvalidArgument.New(err.Error())
		}
		for rowIndex, row := range part.Rows {
			if len(row) == 0 {
				return nil, "", errcode.InvalidArgument.New("button row must be non-empty")
			}
			buttons := []message.Button{}
			for buttonIndex, value := range row {
				if value.Label == "" {
					return nil, "", errcode.InvalidArgument.New("button label is required")
				}
				if _, present := buttonFields[rowIndex][buttonIndex]["url"]; present && value.URL == nil {
					return nil, "", errcode.InvalidArgument.New("button URL must be a string")
				}
				if value.URL != nil {
					buttons = append(buttons, message.URLButton(value.Label, *value.URL))
				} else {
					// 选项仅提交可见标签，点击后按点击者身份开启普通对话。
					buttons = append(buttons, AgentChoice.Button(value.Label, value.Label))
				}
				labels = append(labels, value.Label)
			}
			rows = append(rows, buttons)
		}
		return message.Buttons(rows...), strings.Join(labels, " | "), nil
	default:
		for _, format := range r.description.Extensions {
			if format.Name == part.Type && format.Version == part.Version {
				if format.Status == message.SupportUnsupported {
					return nil, "", errcode.InvalidArgument.New("extension is unsupported")
				}
				if part.Payload == nil {
					return nil, "", errcode.InvalidArgument.New("extension payload is required")
				}
				return contractmessage.Extension(format.AdapterID, format.Name, part.Version, part.Payload), format.Description, nil
			}
		}
		return nil, "", errcode.InvalidArgument.New("unknown format/version; use GetMessageFormat to discover declared formats")
	}
}

// messageSource 校验媒体来源权限与目标支持，复用已上传文件并保留完整来源。
func (r *Round) messageSource(source map[string]string, uploads map[string]message.MediaSource, paths *[]string) (message.MediaSource, error) {
	if len(source) != 1 {
		return message.MediaSource{}, errcode.InvalidArgument.New("source requires exactly one of https_url, media_ref, attachment or local_path")
	}
	for name, value := range source {
		if value == "" {
			return message.MediaSource{}, errcode.InvalidArgument.New("media source must be non-empty")
		}
		switch name {
		case string(message.SourceHTTPSURL):
			parsed, err := url.Parse(value)
			if err != nil || parsed.Scheme != schemeHTTPS || parsed.Host == "" {
				return message.MediaSource{}, errcode.InvalidArgument.New("https_url must be an absolute HTTPS URL")
			}
			return message.MediaSource{HTTPSURL: value}, nil
		case string(message.SourceMediaRef):
			return message.MediaSource{MediaRef: value}, nil
		case "attachment":
			attachment, exists := r.attachments[value]
			if !exists {
				return message.MediaSource{}, errcode.InvalidArgument.Errorf("attachment %q is unavailable in this round", value)
			}
			return attachment, nil
		case "local_path":
			if r.scheduled || r.conversation.User() == "" || !r.conversation.Has(permissionapi.Admin) {
				return message.MediaSource{}, errcode.PermissionDenied.New("local_path requires an interactive Core Admin")
			}
			if !filepath.IsAbs(value) {
				return message.MediaSource{}, errcode.InvalidArgument.New("local_path must be absolute")
			}
			if uploaded, exists := uploads[value]; exists {
				return uploaded, nil
			}
			*paths = append(*paths, value)
			return message.MediaSource{}, nil
		default:
			return message.MediaSource{}, errcode.InvalidArgument.Errorf("unknown source %q", name)
		}
	}
	panic("validated source has one entry")
}

// messageReference 校验消息句柄的目标归属，拒绝越会话引用。
func (r *Round) messageReference(ref string) (string, error) {
	session, id, err := message.ParseRef(ref)
	if err != nil {
		return "", err
	}
	if session != r.target.SID {
		return "", errcode.InvalidArgument.New("message_ref must belong to the current target and instance")
	}
	return id, nil
}

// SendReceipt 将实际发送结果与错误转换为完整物理回执。
func SendReceipt(result *message.SendResult, err error) Receipt {
	receipt := Receipt{Status: receiptUnknown, Parts: []messageDelivery{}}
	if err != nil {
		receipt.Error = err.Error()
	}
	if result == nil {
		return receipt
	}
	receipt.Confirmed = result.Refs()
	receipt.Status = map[message.SendStatus]string{message.SendAccepted: receiptAccepted, message.SendPartial: receiptPartial, message.SendRejected: "rejected", message.SendUnknown: "unknown"}[result.Status]
	for _, part := range result.PartResults {
		delivery := messageDelivery{Index: part.PartIndex, Segments: part.SegmentIndexes, Status: map[message.PartStatus]string{message.PartAccepted: receiptAccepted, message.PartRejected: "rejected", message.PartUnknown: "unknown", message.PartNotAttempted: "not_attempted"}[part.Status], MessageReferences: []string{}}
		if part.Status == message.PartAccepted {
			for _, id := range part.PlatformMessageIDs {
				delivery.MessageReferences = append(delivery.MessageReferences, message.Ref(result.Session, id))
			}
		}
		delivery.IDsUnavailable = part.MessageIDsUnavailable || part.Status == message.PartAccepted && len(delivery.MessageReferences) == 0
		delivery.ResendSafe = part.Status == message.PartRejected || part.Status == message.PartNotAttempted
		if part.Error != nil {
			delivery.Error = part.Error.Error()
		}
		receipt.Parts = append(receipt.Parts, delivery)
	}
	return receipt
}
