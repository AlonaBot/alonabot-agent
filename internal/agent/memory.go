package agent

import (
	"context"
	"encoding/json"
	"fmt"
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
	"gorm.io/gorm"
)

const (
	memoryTarget    = "memory"
	memoryTool      = agentPluginID + "/" + memoryTarget
	userTarget      = "user"
	memoryLimit     = 2200 // 会话笔记的 Unicode 码点上限，包含条目间的换行。
	userMemoryLimit = 1375 // 用户档案的 Unicode 码点上限，包含条目间的换行。
	memorySnapshot  = "memory_snapshot"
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

// memoryRecord 把一个作用域下的全部记忆条目按顺序存成一行。码点上限按条目以换行连接后的完整文本计算，因此整行读写。
type memoryRecord struct {
	Target   string   `gorm:"primaryKey;autoIncrement:false" json:"target"`
	Scope    string   `gorm:"primaryKey;autoIncrement:false" json:"scope"` // 会话键或 Actor 的外部用户 ID。
	Instance string   `gorm:"primaryKey;autoIncrement:false" json:"instance"`
	Entries  []string `gorm:"serializer:json;not null" json:"entries"`
}

// TableName 固定 Agent 受管数据库中记忆的表名。
func (memoryRecord) TableName() string { return "memory_record" }

// chatIdentity 限定记忆作用域所需的可信身份。
type chatIdentity interface {
	Session() string
	Instance() string
	User() string
}

// sessionKey 返回聊天键：会话 SID@实例。会话笔记按它归属。
func sessionKey(c interface {
	Session() string
	Instance() string
}) string {
	return c.Session() + "@" + c.Instance()
}

// conversationKey 只为启用成员会话的群消息追加完整用户身份；笔记仍使用聊天键。
func conversationKey(c interface {
	chatIdentity
	Config() config.Values
	ChatType() message.ChatType
}) string {
	key := sessionKey(c)
	if c.Config().Bool("member_sessions") && c.ChatType() == message.ChatGroup && c.User() != "" {
		return key + "@" + c.User()
	}
	return key
}

// memoryScope 返回 target 对应的记录主键：memory 归属聊天键，user 归属触发者的外部用户 ID；缺少所需身份时返回 FailedPrecondition。
func memoryScope(c chatIdentity, target string) (memoryRecord, error) {
	record := memoryRecord{Target: target, Instance: c.Instance()}
	switch target {
	case memoryTarget:
		if c.Session() == "" || record.Instance == "" {
			return record, errcode.FailedPrecondition.New("memory requires a default target")
		}
		record.Scope = sessionKey(c)
	case userTarget:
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

// readMemory 读取 scope 主键对应的记录；不存在时返回 Entries 为空的 scope。
func readMemory(db *gorm.DB, scope memoryRecord) (memoryRecord, error) {
	err := db.Where(&scope).Limit(1).Find(&scope).Error
	return scope, err
}

// registerMemory 为私有工具和既有私有 RPC 登记同一记忆操作。
func registerMemory(p *sdk.Plugin) {
	tool.Register(p, tool.Tool[memoryRequest, memoryResponse]{
		Descriptor: tool.Descriptor{
			Name:          memoryTarget,
			Description:   "Update chat notes or the current user's profile with ordered add, patch, or remove operations. patch and remove require old_text matching exactly one entry. The whole group is atomic.",
			DefaultPolicy: tool.DefaultAllow,
			Effect:        tool.Write,
			Access:        tool.AccessPrivate,
		},
		Handler: func(c *sdk.ToolContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, applyMemory(c, in)
		},
	})
	rpc.Register(p, rpc.JSON[memoryRequest, memoryResponse](memoryTool)).Access(rpc.AccessPrivate).
		Handle(func(c *sdk.RPCContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, applyMemory(c, in)
		})
}

// applyMemory 校验记忆开关和可信作用域，在同一事务中执行整批操作。
func applyMemory(c interface {
	context.Context
	chatIdentity
	Config() config.Values
}, in memoryRequest) error {
	// 1. 校验开关、请求及每项操作的可信作用域。
	if !c.Config().Bool("memory_enabled") {
		return errcode.FailedPrecondition.New("built-in memory is disabled")
	}
	if len(in.Operations) == 0 {
		return errcode.InvalidArgument.New("memory operations must not be empty")
	}
	scopes := make(map[string]memoryRecord)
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

// updateMemory 在一个事务内按顺序执行 operations，任一操作失败或超出码点上限时整体回滚。
func updateMemory(db *gorm.DB, scopes map[string]memoryRecord, operations []memoryOperation) error {
	// 1. 所有操作只改事务内的副本，混合笔记和档案也共用同一次提交。
	return db.Transaction(func(tx *gorm.DB) error {
		records := make(map[string]memoryRecord, len(scopes))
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
			case "add":
				if operation.Text == "" {
					return errcode.InvalidArgument.New("memory text must not be empty")
				}
				record.Entries = append(record.Entries, operation.Text)
			case "patch", "remove":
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
				if operation.Op == "patch" {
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
			if target == userTarget {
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

		for _, target := range []string{memoryTarget, userTarget} {
			if record, ok := records[target]; ok {
				if err := tx.Save(&record).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// memoryText 返回 target 的记忆条目以换行连接后的文本；memory_enabled 关闭时返回空串。
func memoryText(ctx context.Context, db *gorm.DB, c interface {
	chatIdentity
	Config() config.Values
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

// conversationMemory 返回会话历史和用户档案文本，调用方须持有会话锁。memory_enabled 开启且 Core 会话还没有任何条目时，
// 先把当前会话笔记写成 memory_snapshot 条目并登记会话目录；之后笔记变化不影响该会话的快照。memory_enabled 关闭时档案为空串。
func (a *component) conversationMemory(c *sdk.ContinuationContext, db *gorm.DB, key string) ([]conversationEntry, string, error) {
	if !c.Config().Bool("memory_enabled") {
		history, err := readConversation(c, key)
		return history, "", err
	}

	profile, err := memoryText(c, db, c, userTarget)
	if err != nil {
		return nil, "", err
	}
	entries, _, _, err := conversation.List(c, key, 0)
	if err != nil {
		return nil, "", err
	}

	if len(entries) == 0 {
		notes, err := memoryText(c, db, c, memoryTarget)
		if err != nil {
			return nil, "", err
		}
		encoded, err := json.Marshal(conversationEntry{Role: roleSystem, Kind: memorySnapshot, Content: notes})
		if err != nil {
			return nil, "", fmt.Errorf("encode memory snapshot: %w", err)
		}
		if _, err := conversation.Append(c, key, encoded); err != nil {
			return nil, "", err
		}
		if err := db.WithContext(c).Save(&conversationRecord{Key: key}).Error; err != nil {
			return nil, "", err
		}
	}

	history, err := readConversation(c, key)
	return history, profile, err
}

// memoryError 记录记忆读取失败并回复用户；请求已取消时只返回取消原因。
func memoryError(c *sdk.ContinuationContext, err error) error {
	if c.Err() != nil {
		return c.Err()
	}
	c.Logger().ErrorContext(c, "memory read failed", "error", err)
	return c.Reply(formatServiceError(c, "agent.memory_error", err))
}
