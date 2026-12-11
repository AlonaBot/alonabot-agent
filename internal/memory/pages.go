package memory

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

// Record 登记本插件写入的完整会话键，正文和 tool_calls 保存在 Core 条目中。
type Record struct {
	Key string `gorm:"primaryKey;autoIncrement:false" json:"key"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (Record) TableName() string { return "conversation_record" }

// PageMemory 按管理页输入读取、替换或删除记忆，写入仍遵循既有条目与长度校验。
func (a *Store) PageMemory(r *http.Request) (any, int, error) {
	db, err := gormdb.Open(r.Context())
	if err != nil {
		return nil, 0, err
	}
	db = db.WithContext(r.Context())
	if r.Method == http.MethodGet {
		records := []MemoryRecord{}
		if err := db.Order("target, scope, instance").Find(&records).Error; err != nil {
			return nil, 0, err
		}
		for i := range records {
			if records[i].Entries == nil {
				records[i].Entries = []string{}
			}
		}
		return struct {
			Records []MemoryRecord `json:"records"`
		}{records}, http.StatusOK, nil
	}
	var input struct {
		Target     string   `json:"target"`
		Scope      string   `json:"scope"`
		Instance   string   `json:"instance"`
		Entries    []string `json:"entries,omitempty"`
		Operations []struct {
			Op      string `json:"op"`
			Text    string `json:"text,omitempty"`
			OldText string `json:"old_text,omitempty"`
		} `json:"operations,omitempty"`
	}
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, 0, err
	}
	input.Scope = strings.TrimSpace(input.Scope)
	input.Instance = strings.TrimSpace(input.Instance)
	if (input.Target != memoryTarget && input.Target != UserTarget) || input.Scope == "" || input.Instance == "" {
		return nil, 0, errcode.InvalidArgument.New("target, scope and instance are required")
	}
	scope := MemoryRecord{Target: input.Target, Scope: input.Scope, Instance: input.Instance}
	if r.Method == http.MethodDelete {
		return struct{}{}, http.StatusOK, db.Delete(&scope).Error
	}
	if r.Method == http.MethodPost {
		existing, err := readMemory(db, scope)
		if err != nil {
			return nil, 0, err
		}
		if len(existing.Entries) > 0 {
			return nil, 0, errcode.AlreadyExists.New("memory record already exists")
		}
		operations := make([]memoryOperation, 0, len(input.Entries))
		for _, text := range input.Entries {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			operations = append(operations, memoryOperation{Target: input.Target, Op: memoryAdd, Text: trimmed})
		}
		if len(operations) == 0 {
			return nil, 0, errcode.InvalidArgument.New("at least one non-empty entry is required")
		}
		if err := updateMemory(db, map[string]MemoryRecord{input.Target: scope}, operations); err != nil {
			return nil, 0, err
		}
		record, err := readMemory(db, scope)
		if record.Entries == nil {
			record.Entries = []string{}
		}
		return record, http.StatusCreated, err
	}
	if len(input.Operations) == 0 {
		return nil, 0, errcode.InvalidArgument.New("operations must not be empty")
	}
	operations := make([]memoryOperation, len(input.Operations))
	for i, operation := range input.Operations {
		operations[i] = memoryOperation{Target: input.Target, Op: operation.Op, Text: operation.Text, OldText: operation.OldText}
	}
	if err := updateMemory(db, map[string]MemoryRecord{input.Target: scope}, operations); err != nil {
		return nil, 0, err
	}
	record, err := readMemory(db, scope)
	if record.Entries == nil {
		record.Entries = []string{}
	}
	return record, http.StatusOK, err
}

// PageConversation 分页返回 Core 保存的原始条目 JSON，或串行清空指定会话。
func (a *Store) PageConversation(r *http.Request) (any, error) {
	query := r.URL.Query()
	key := query.Get("key")
	if r.Method == http.MethodDelete {
		if strings.TrimSpace(key) == "" {
			return nil, errcode.InvalidArgument.New("key is required")
		}
		db, err := gormdb.Open(r.Context())
		if err != nil {
			return nil, err
		}
		lock := a.SessionLock(key)
		lock.Lock()
		defer lock.Unlock()
		if err := conversationapi.Clear(r.Context(), key); err != nil {
			return nil, fmt.Errorf("clear conversation: %w", err)
		}
		if err := db.WithContext(r.Context()).Delete(&Record{Key: key}).Error; err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
	if key == "" {
		db, err := gormdb.Open(r.Context())
		if err != nil {
			return nil, err
		}
		records := []Record{}
		if err := db.WithContext(r.Context()).Order("key").Find(&records).Error; err != nil {
			return nil, err
		}
		existing := make([]Record, 0, len(records))
		for _, record := range records {
			exists, err := func() (bool, error) {
				// 与会话追加和 reset 串行，空目录清理不会删掉刚登记的新会话。
				lock := a.SessionLock(record.Key)
				lock.Lock()
				defer lock.Unlock()
				entries, _, _, err := conversationapi.List(r.Context(), record.Key, 0)
				if err != nil {
					return false, fmt.Errorf("check conversation directory: %w", err)
				}
				if len(entries) == 0 {
					return false, db.WithContext(r.Context()).Delete(&record).Error
				}
				return true, nil
			}()
			if err != nil {
				return nil, err
			}
			if exists {
				existing = append(existing, record)
			}
		}

		records = existing
		return struct {
			Conversations []Record `json:"conversations"`
		}{records}, err
	}
	var from uint64
	if raw := query.Get("from_seq"); raw != "" {
		var err error
		from, err = strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, errcode.InvalidArgument.New("from_seq must be an unsigned integer")
		}
	}
	entries, next, more, err := conversationapi.List(r.Context(), key, from)
	if err != nil {
		return nil, fmt.Errorf("list conversation: %w", err)
	}
	type entry struct {
		Seq   uint64          `json:"seq"`
		Entry json.RawMessage `json:"entry"`
	}
	listed := make([]entry, 0, len(entries))
	for _, stored := range entries {
		listed = append(listed, entry{stored.Seq, stored.Entry})
	}
	return struct {
		Entries []entry `json:"entries"`
		NextSeq uint64  `json:"next_seq"`
		More    bool    `json:"more"`
	}{listed, next, more}, nil
}
