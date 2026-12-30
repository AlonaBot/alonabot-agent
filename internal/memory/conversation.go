package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// RichCategory 标记 SendMessage 写入的历史条目，正文为格式摘要与投递回执，不是模型的原话。
const RichCategory = "rich"

// EditCategory 保存原地编辑确认后的完整正文，MessageRefs 只含原消息句柄。
const EditCategory = "edit"

// 助手条目的投递状态；完整送达时省略。
const (
	DeliveryUnknown = "unknown"
	DeliveryFailed  = "failed"
)

// Entry 保存 Core 会话条目及安全工具调用摘要；Category 沿用已发布的 kind JSON 键，Seq 仅供本轮校验。
type Entry struct {
	MessageAccount string            `json:"message_account,omitempty"` // 消息句柄所属的机器人账号，独立于可见文本。
	MessageRefs    []string          `json:"message_refs,omitempty"`    // 入站、可读引用或平台已确认的投递。
	DeletedRefs    []string          `json:"deleted_refs,omitempty"`    // 已确认撤回的目标，防止历史重放重新启用。
	EventHeader    string            `json:"event_header,omitempty"`    // 事件身份与外部显示字段，独立于原始正文。
	Role           string            `json:"role"`
	Category       string            `json:"kind,omitempty"`
	Speaker        string            `json:"speaker,omitempty"` // 群聊 user 条目的平台外部用户 ID。
	Content        string            `json:"content"`
	DeliveryStatus string            `json:"delivery_status,omitempty"` // 投递结果状态，不包含未确认正文。
	ImagesRejected bool              `json:"images_rejected,omitempty"` // 新图片随请求被拒时保留原件，重放时省略整条消息的图片。
	Images         []uint64          `json:"images,omitempty"`
	ImageLegends   map[uint64]string `json:"image_legends,omitempty"` // 按会话图片编号保存拼图说明。
	ImagePaths     []string          `json:"image_paths,omitempty"`   // 与 Images 同序的片段路径，供模型区分合并和追补的图片。
	ToolCalls      []ToolCallRecord  `json:"tool_calls,omitempty"`
	Capabilities   *Capabilities     `json:"capabilities,omitempty"`
	Compression    *Checkpoint       `json:"compression,omitempty"`
	Seq            uint64            `json:"-"` // 读取时保留 Core 序号，校验图片所属条目；不写入 JSON。
}

// ModelText 返回模型可见的条目正文；投递不完整时说明用户实际看到的范围。
func (e Entry) ModelText() string {
	switch e.DeliveryStatus {
	case "":
		return e.Content
	case DeliveryUnknown:
		return e.Content + "\n\n[Delivery result unknown: the user has seen the text above; any later text may or may not have arrived.]\n"
	default:
		return e.Content + "\n\n[Delivery incomplete: the user has seen only the text above; the rest was not delivered.]\n"
	}
}

// ReadConversation 分页读取 Core 会话，按编辑回执重建可见正文，保留序号供压缩器选择范围。
func (*Store) ReadConversation(ctx context.Context, key string) ([]Entry, error) {
	var recent []Entry
	var from uint64
	for {
		entries, next, more, err := conversationapi.List(ctx, key, from)
		if err != nil {
			return nil, err
		}
		for _, stored := range entries {
			var entry Entry
			if err := json.Unmarshal(stored.Entry, &entry); err != nil {
				return nil, fmt.Errorf("decode conversation entry %d: %w", stored.Seq, err)
			}
			entry.Seq = stored.Seq
			recent = append(recent, entry)
		}
		if !more {
			break
		}
		from = next
	}
	applyEdits(recent)
	return recent, nil
}

// applyEdits 从后向前保留同一账号及句柄的最后一次编辑。流式回执可重复同一句柄，引用快照和含不同句柄的合并正文保留原样。
func applyEdits(entries []Entry) {
	type target struct{ account, ref string }
	edited := make(map[target]bool)
	for i := len(entries) - 1; i >= 0; i-- {
		e := &entries[i]
		if e.Role != provider.RoleAssistant || len(e.MessageRefs) == 0 {
			continue
		}
		key := target{e.MessageAccount, e.MessageRefs[0]}
		if slices.ContainsFunc(e.MessageRefs[1:], func(ref string) bool { return ref != key.ref }) {
			continue
		}
		if edited[key] {
			e.Content, e.Category, e.DeliveryStatus = "", "", ""
			e.MessageRefs = nil
		} else if e.Category == EditCategory {
			edited[key] = true
		}
	}
}

// Checkpoint 标记同一压缩模式已覆盖的最后一个 Core 历史序号。
type Checkpoint struct {
	Mode            string `json:"mode"`             // 产生检查点的压缩模式；只有与当前策略相同的检查点生效
	ThroughSequence uint64 `json:"through_sequence"` // 被覆盖的最后一条 Core 会话序号（含）
}
