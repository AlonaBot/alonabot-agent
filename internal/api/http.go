package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

type pageFailure struct {
	Description string `json:"description"`
	Code        string `json:"code,omitempty"`
	Partial     bool   `json:"partial,omitempty"`
	Key         string `json:"key,omitempty"`
}

// partialChange 保留部分生效的结果，原错只用于错误链和状态码映射。
type partialChange struct {
	cause       error
	description string
	key         string
}

// Error 仅提供可公开的说明，避免拼入撤销错误和文件路径。
func (e *partialChange) Error() string { return e.description }

// Unwrap 保留操作与补偿的完整错误链。
func (e *partialChange) Unwrap() error { return e.cause }

// pageError 将领域错误码映射为 HTTP 状态和页面提示。InvalidArgument 和 AlreadyExists 直接展示错误文本，调用方须提供可公开的说明。
func pageError(w http.ResponseWriter, r *http.Request, err error) {
	if failure, ok := err.(*mcpPartialFailure); ok {
		writeHTTPJSON(w, http.StatusInternalServerError, failure)
		return
	}
	code := errcode.Of(err)
	status, description := http.StatusInternalServerError, "Could not complete the operation."
	switch code {
	case errcode.InvalidArgument:
		status, description = http.StatusBadRequest, err.Error()
	case errcode.NotFound:
		status, description = http.StatusNotFound, "The requested record does not exist."
	case errcode.AlreadyExists:
		status, description = http.StatusConflict, err.Error()
	case errcode.ResourceExhausted:
		status, description = http.StatusBadRequest, "Memory exceeds the Unicode code point limit."
	}
	slog.Error("agent page operation failed", "path", r.URL.Path, "error", err)
	failure := pageFailure{Description: description}
	if change, ok := err.(*partialChange); ok {
		failure.Description, failure.Partial, failure.Key = change.description, true, change.key
	}
	if code != 0 {
		failure.Code = code.String()
	}
	writeHTTPJSON(w, status, failure)
}

const pagePrefix = "/pages/api/"

// page 将一次操作的结果写成 JSON。失败时由入口统一记录原错并决定公开内容。
func page(status int, handle func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := handle(r)
		if err != nil {
			pageError(w, r, err)
			return
		}
		writeHTTPJSON(w, status, result)
	}
}

// pageInput 只在完整请求通过严格解码后调用业务操作。
func pageInput[T any](status int, handle func(*http.Request, T) (any, error)) http.HandlerFunc {
	return page(status, func(r *http.Request) (any, error) {
		var input T
		if err := decodePageRequest(r, &input); err != nil {
			return nil, err
		}
		return handle(r, input)
	})
}

// reloadInput 允许重载请求省略空对象。
func reloadInput(r *http.Request) error {
	if r.ContentLength == 0 {
		return nil
	}
	return decodePageRequest(r, &struct{}{})
}

// decodePageRequest 严格解码单个页面请求，保留解码原因及 InvalidArgument 错误码。
func decodePageRequest(r *http.Request, value any) error {
	if err := httpapi.DecodeJSON(r.Body, value); err != nil {
		return fmt.Errorf("decode page request: %w", errcode.InvalidArgument.New(err.Error()))
	}
	return nil
}

// writeHTTPJSON 设置 JSON 响应头和状态码，再编码完整结果。
func writeHTTPJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Debug("Agent could not write the HTTP response", "error", err)
	}
}
