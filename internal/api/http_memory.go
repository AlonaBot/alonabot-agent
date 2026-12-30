package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/permission/request"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
)

type memoryAdministration interface {
	ListRecords(context.Context) ([]memory.MemoryRecord, error)
	CreateRecord(context.Context, memory.MemoryRecord, []string) (memory.MemoryRecord, error)
	PatchRecord(context.Context, memory.MemoryRecord, []memory.Operation) (memory.MemoryRecord, error)
	DeleteRecord(context.Context, memory.MemoryRecord) error
	ResetConversation(context.Context, string, func(context.Context, string, uint64)) error
}

// RegisterMemoryHTTP 仅向 WebUI 主界面开放删除记忆和清空会话。
func RegisterMemoryHTTP(p *sdk.Plugin, store memoryAdministration, reset func(context.Context, string, uint64)) {
	const path = pagePrefix + "memory"
	p.HTTP(http.MethodGet, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		records, err := store.ListRecords(r.Context())
		return map[string][]memory.MemoryRecord{"records": records}, err
	}))
	p.HTTP(http.MethodPost, path).Handle(memoryWrite(http.StatusCreated, func(ctx context.Context, scope memory.MemoryRecord, input memoryInput) (any, error) {
		return store.CreateRecord(ctx, scope, input.Entries)
	}))
	p.HTTP(http.MethodPatch, path).Handle(memoryWrite(http.StatusOK, func(ctx context.Context, scope memory.MemoryRecord, input memoryInput) (any, error) {
		if len(input.Operations) == 0 {
			return nil, errcode.InvalidArgument.New("operations must not be empty")
		}
		operations := make([]memory.Operation, len(input.Operations))
		for i, op := range input.Operations {
			operations[i] = memory.Operation{Target: scope.Target, Op: op.Op, Text: op.Text, OldText: op.OldText}
		}
		return store.PatchRecord(ctx, scope, operations)
	}))
	p.HTTP(http.MethodDelete, path).Permission(request.WebUI).Handle(memoryWrite(http.StatusOK, func(ctx context.Context, scope memory.MemoryRecord, _ memoryInput) (any, error) {
		return struct{}{}, store.DeleteRecord(ctx, scope)
	}))
	p.HTTP(http.MethodDelete, pagePrefix+"conversation").Permission(request.WebUI).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		key := r.URL.Query().Get("key")
		if strings.TrimSpace(key) == "" {
			return nil, errcode.InvalidArgument.New("key is required")
		}
		return struct{}{}, store.ResetConversation(r.Context(), key, reset)
	}))
}

type memoryInput struct {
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

// memoryWrite 对三种写操作沿用相同的输入字段，操作目标只从外层作用域取得。
func memoryWrite(status int, apply func(context.Context, memory.MemoryRecord, memoryInput) (any, error)) http.HandlerFunc {
	return pageInput(status, func(r *http.Request, input memoryInput) (any, error) {
		scope := memory.MemoryRecord{Target: input.Target, Scope: strings.TrimSpace(input.Scope), Instance: strings.TrimSpace(input.Instance)}
		if (scope.Target != memory.ChatTarget && scope.Target != memory.UserTarget) || scope.Scope == "" || scope.Instance == "" {
			return nil, errcode.InvalidArgument.New("target, scope and instance are required")
		}
		return apply(r.Context(), scope, input)
	})
}
