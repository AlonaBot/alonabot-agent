package memory

import (
	"context"
	"encoding/json"
	"fmt"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
)

// Entry 保存 Core 会话条目及安全工具调用摘要；Category 沿用已发布的 kind JSON 键，Seq 仅供本轮校验。
type Entry struct {
	References   []string         `json:"references,omitempty"`   // 入站与已投递消息的会话内去重句柄。
	EventHeader  string           `json:"event_header,omitempty"` // 事件身份与外部显示字段，独立于原始正文。
	Role         string           `json:"role"`
	Category     string           `json:"kind,omitempty"`
	Speaker      string           `json:"speaker,omitempty"` // 群聊 user 条目的平台外部用户 ID。
	Content      string           `json:"content"`
	Images       []uint64         `json:"images,omitempty"`
	ImagePaths   []string         `json:"image_paths,omitempty"` // 与 Images 同序的节点路径；普通顶层图片省略。
	ToolCalls    []ToolCallRecord `json:"tool_calls,omitempty"`
	Capabilities *Capabilities    `json:"capabilities,omitempty"`
	Compression  *Checkpoint      `json:"compression,omitempty"`
	Seq          uint64           `json:"-"` // 读取时保留 Core 序号，校验图片所属条目；不写入 JSON。
}

// ReadConversation 分页读取 Core 会话原始条目并保留序号，模型可见范围交由压缩器选择。
func ReadConversation(ctx context.Context, key string) ([]Entry, error) {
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
	return recent, nil
}

// Checkpoint 标记同一压缩模式已覆盖的最后一个 Core 历史序号。
type Checkpoint struct {
	Mode            string `json:"mode"`             // 产生检查点的压缩模式；只有与当前策略相同的检查点生效
	ThroughSequence uint64 `json:"through_sequence"` // 被覆盖的最后一条 Core 会话序号（含）
}
