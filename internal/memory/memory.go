package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentprovider "github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// Agent 记忆工具和管理页共用的操作值。
const (
	memoryAdd    = "add"
	memoryPatch  = "patch"
	memoryRemove = "remove"
)

const (
	memoryTarget = "memory"
	// MemoryTool 保留内置记忆的 Core 策略键和既有 RPC 名称。
	MemoryTool = agentconfig.AgentPluginID + "/" + memoryTarget
	// UserTarget 选择可信当前用户的档案作用域。
	UserTarget      = "user"
	memoryLimit     = 2200 // 会话笔记的 Unicode 码点上限，包含条目间的换行。
	userMemoryLimit = 1375 // 用户档案的 Unicode 码点上限，包含条目间的换行。
	// MemorySnapshot 标记会话首次冻结的笔记历史。
	MemorySnapshot = "memory_snapshot"
)

// memoryOperation 描述 memory 工具的一项操作。
type memoryOperation struct {
	Op      string `json:"op"`                 // add、patch、remove。
	Target  string `json:"target"`             // memory、user。
	Text    string `json:"text,omitempty"`     // add 与 patch 写入的新条目文本。
	OldText string `json:"old_text,omitempty"` // patch 与 remove 用于定位条目的子串，须恰好包含在一个已有条目中。
}

// memoryRequest 携带 memory 工具的操作列表，Operations 按顺序在同一事务中执行。
type memoryRequest struct {
	Operations []memoryOperation `json:"operations"`
}

// memoryResponse 不含字段：memory 工具成功时不返回内容。
type memoryResponse struct{}

// MemoryRecord 把一个可信作用域的有序记忆条目保存在同一数据库行。
type MemoryRecord struct {
	Target   string   `gorm:"primaryKey;autoIncrement:false" json:"target"`
	Scope    string   `gorm:"primaryKey;autoIncrement:false" json:"scope"` // 会话键或 Actor 的外部用户 ID。
	Instance string   `gorm:"primaryKey;autoIncrement:false" json:"instance"`
	Entries  []string `gorm:"serializer:json;not null" json:"entries"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (MemoryRecord) TableName() string { return "memory_record" }

// chatIdentity 限定记忆作用域所需的可信身份。
type chatIdentity interface {
	AdapterID() string
	Session() string
	Instance() string
	User() string
}

// conversationIdentity 提供会话分流所需的可信身份和配置。
type conversationIdentity interface {
	chatIdentity
	Config() config.Config
	ChatType() message.ChatType
}

// SharedGroupConversation 判断群聊是否共用历史，缺少成员身份时仍使用共享键。
func SharedGroupConversation(c conversationIdentity) bool {
	return c.ChatType() == message.ChatGroup && (!c.Config().Bool("member_sessions") || c.User() == "")
}

// ConversationKey 沿用聊天存储键，仅为独立群成员会话追加可信用户身份。
func ConversationKey(c conversationIdentity) (string, error) {
	return ConversationKeyFor(c.AdapterID(), c.Session(), c.ChatType(), c.User(), c.Config().Bool("member_sessions"))
}

// ConversationKeyFor 按已知平台与目标会话身份生成与 ConversationKey 一致的存储键，
// 供显式会话、跨会话与后台轮次复用同一历史作用域。
func ConversationKeyFor(platform, sid string, chatType message.ChatType, user string, memberSessions bool) (string, error) {
	key, err := sessionKey(platform, sid)
	if err != nil {
		return "", err
	}
	if chatType == message.ChatGroup && memberSessions && user != "" {
		return key + "@" + user, nil
	}
	return key, nil
}

// memoryScope 按笔记或用户档案解析可信存储主键，缺少必要身份时返回明确错误。
func memoryScope(c chatIdentity, target string) (MemoryRecord, error) {
	record := MemoryRecord{Target: target, Instance: c.Instance()}
	switch target {
	case memoryTarget:
		if c.Session() == "" || record.Instance == "" {
			return record, errcode.FailedPrecondition.New("memory requires a default target")
		}
		var err error
		record.Scope, err = sessionKey(c.AdapterID(), c.Session())
		return record, err
	case UserTarget:
		_, user, err := message.ParseUID(c.User())
		if err != nil || record.Instance == "" {
			return record, errcode.FailedPrecondition.New("user memory requires an actor and instance")
		}
		record.Scope = user
	default:
		return record, errcode.InvalidArgument.New("unknown memory target")
	}
	return record, nil
}

// readMemory 读取指定作用域的记忆，首次访问时保留空作用域记录。
func readMemory(db *gorm.DB, scope MemoryRecord) (MemoryRecord, error) {
	err := db.Where(&scope).Limit(1).Find(&scope).Error
	return scope, err
}

// RegisterMemory 为私有工具和既有 RPC 登记共用的原子记忆操作。
func RegisterMemory(p *sdk.Plugin) {
	p.Tool(memoryTarget).
		Visible().
		Description("Store durable chat notes or facts about the current user. Apply ordered add, patch, or remove operations atomically. Use old_text matching exactly one entry for patch or remove.").
		DefaultPolicy(tool.DefaultAllow).
		Effect(tool.Write).
		Access(tool.AccessPrivate).
		Handle(func(c *sdk.ToolContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, applyMemory(c, in)
		})
	p.RPC(rpc.JSON[memoryRequest, memoryResponse](MemoryTool)).Access(rpc.AccessPrivate).
		Handle(func(c *sdk.RPCContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, applyMemory(c, in)
		})
}

// applyMemory 校验开关、操作与可信身份，在同一数据库事务中更新相关记忆。
func applyMemory(c interface {
	context.Context
	chatIdentity
	Config() config.Config
}, in memoryRequest) error {
	// 1. 校验开关、请求及每项操作的可信作用域。
	if !c.Config().Bool("memory_enabled") {
		return errcode.FailedPrecondition.New("built-in memory is disabled")
	}
	if len(in.Operations) == 0 {
		return errcode.InvalidArgument.New("memory operations must not be empty")
	}
	scopes := make(map[string]MemoryRecord)
	for _, operation := range in.Operations {
		scope, err := memoryScope(c, operation.Target)
		if err != nil {
			return err
		}
		scopes[operation.Target] = scope
	}

	// 2. 用原调用上下文打开数据库并提交事务。
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	return updateMemory(db.WithContext(c), scopes, in.Operations)
}

// updateMemory 依序修改事务内的记忆副本，全部约束通过后一次保存。
func updateMemory(db *gorm.DB, scopes map[string]MemoryRecord, operations []memoryOperation) error {
	// 1. 所有操作只改事务内的副本，混合笔记和档案也共用同一次提交。
	return db.Transaction(func(tx *gorm.DB) error {
		records := make(map[string]MemoryRecord, len(scopes))
		for target, scope := range scopes {
			record, err := readMemory(tx, scope)
			if err != nil {
				return err
			}
			records[target] = record
		}
		for _, operation := range operations {
			record := records[operation.Target]
			switch operation.Op {
			case memoryAdd:
				if operation.Text == "" {
					return errcode.InvalidArgument.New("memory text must not be empty")
				}
				record.Entries = append(record.Entries, operation.Text)
			case memoryPatch, memoryRemove:
				if operation.OldText == "" {
					return errcode.InvalidArgument.New("old_text must not be empty")
				}
				found := -1
				for index, text := range record.Entries {
					if strings.Contains(text, operation.OldText) {
						if found != -1 {
							return errcode.InvalidArgument.New("old_text matches multiple entries")
						}
						found = index
					}
				}
				if found == -1 {
					return errcode.InvalidArgument.New("old_text does not match an entry")
				}
				if operation.Op == memoryPatch {
					if operation.Text == "" {
						return errcode.InvalidArgument.New("memory text must not be empty")
					}
					record.Entries[found] = operation.Text
				} else {
					record.Entries = append(record.Entries[:found], record.Entries[found+1:]...)
				}
			default:
				return errcode.InvalidArgument.New("unknown memory operation")
			}
			records[operation.Target] = record
		}

		// 2. 检查最终保存和注入的完整文本，全部通过后才开始写库。
		for target, record := range records {
			limit := memoryLimit
			if target == UserTarget {
				limit = userMemoryLimit
			}
			if utf8.RuneCountInString(strings.Join(record.Entries, "\n")) > limit {
				return errcode.ResourceExhausted.New("memory exceeds Unicode code point limit")
			}
			seen := make(map[string]bool, len(record.Entries))
			for _, text := range record.Entries {
				if seen[text] {
					return errcode.InvalidArgument.New("duplicate memory entry")
				}
				seen[text] = true
				if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
					return errcode.InvalidArgument.New("memory contains Unicode format characters")
				}
			}
		}

		for _, target := range []string{memoryTarget, UserTarget} {
			if record, ok := records[target]; ok {
				if err := tx.Save(&record).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// MemoryText 按目标作用域读取并连接记忆条目，关闭记忆时返回空文本。
func MemoryText(ctx context.Context, db *gorm.DB, c interface {
	chatIdentity
	Config() config.Config
}, target string) (string, error) {
	if !c.Config().Bool("memory_enabled") {
		return "", nil
	}
	scope, err := memoryScope(c, target)
	if err != nil {
		return "", err
	}
	record, err := readMemory(db.WithContext(ctx), scope)
	if err != nil {
		return "", err
	}
	return strings.Join(record.Entries, "\n"), nil
}

// conversationMemoryIdentity 描述冻结笔记快照与读取档案所需的会话身份。
type conversationMemoryIdentity interface {
	context.Context
	chatIdentity
	Config() config.Config
}

// ConversationMemory 在首次会话冻结笔记快照，再读取完整历史和可选的用户档案。
func (a *Store) ConversationMemory(c conversationMemoryIdentity, db *gorm.DB, key string, readProfile bool) ([]Entry, string, error) {
	if !c.Config().Bool("memory_enabled") {
		history, err := ReadConversation(c, key)
		return history, "", err
	}

	profile := ""
	var err error
	if readProfile {
		profile, err = MemoryText(c, db, c, UserTarget)
		if err != nil {
			return nil, "", err
		}
	}
	entries, _, _, err := conversation.List(c, key, 0)
	if err != nil {
		return nil, "", err
	}

	if len(entries) == 0 {
		notes, err := MemoryText(c, db, c, memoryTarget)
		if err != nil {
			return nil, "", err
		}
		encoded, err := json.Marshal(Entry{Role: agentprovider.RoleSystem, Category: MemorySnapshot, Content: notes})
		if err != nil {
			return nil, "", fmt.Errorf("encode memory snapshot: %w", err)
		}
		if _, err := conversation.Append(c, key, encoded); err != nil {
			return nil, "", err
		}
		if err := db.WithContext(c).Save(&Record{Key: key}).Error; err != nil {
			return nil, "", err
		}
	}

	history, err := ReadConversation(c, key)
	return history, profile, err
}

// MemoryError 记录记忆读取失败并回复本地化提示，已取消时返回取消原因。
func MemoryError(c *sdk.ContinuationContext, err error) error {
	if c.Err() != nil {
		return c.Err()
	}
	slog.Error("memory read failed", "error", err)
	return c.Reply(agentconfig.FormatServiceError(c, "agent.memory_error", err))
}
