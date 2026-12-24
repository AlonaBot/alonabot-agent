package memory

import (
	"context"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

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
	if (input.Target != ChatTarget && input.Target != UserTarget) || input.Scope == "" || input.Instance == "" {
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
		operations := make([]Operation, 0, len(input.Entries))
		for _, text := range input.Entries {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			operations = append(operations, Operation{Target: input.Target, Op: memoryAdd, Text: trimmed})
		}
		if len(operations) == 0 {
			return nil, 0, errcode.InvalidArgument.New("at least one non-empty entry is required")
		}
		if err := updateMemory(db, map[string]MemoryRecord{input.Target: scope}, operations, ""); err != nil {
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
	operations := make([]Operation, len(input.Operations))
	for i, operation := range input.Operations {
		operations[i] = Operation{Target: input.Target, Op: operation.Op, Text: operation.Text, OldText: operation.OldText}
	}
	if err := updateMemory(db, map[string]MemoryRecord{input.Target: scope}, operations, ""); err != nil {
		return nil, 0, err
	}
	record, err := readMemory(db, scope)
	if record.Entries == nil {
		record.Entries = []string{}
	}
	return record, http.StatusOK, err
}

// PageConversation 串行清空指定会话的历史与图片，并停止仍在生成的旧轮次。
func (a *Store) PageConversation(r *http.Request, cancelOld func(context.Context, string, uint64)) (any, error) {
	key := r.URL.Query().Get("key")
	if strings.TrimSpace(key) == "" {
		return nil, errcode.InvalidArgument.New("key is required")
	}
	return struct{}{}, a.ResetConversation(r.Context(), key, cancelOld)
}
