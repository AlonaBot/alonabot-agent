package httpapi

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

type pageFailure struct {
	Description string `json:"description"`
	Code        string `json:"code,omitempty"`
}

// PageError 记录原错并将领域错误码映射为 HTTP 状态和页面提示。InvalidArgument 和 AlreadyExists 直接展示错误文本，调用方须提供可公开的说明。
func PageError(w http.ResponseWriter, r *http.Request, err error) {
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
	if code != 0 {
		failure.Code = code.String()
	}
	WriteModelJSON(w, status, failure)
}

// DecodePageRequest 严格解码单个页面请求，保留解码原因及 InvalidArgument 错误码。
func DecodePageRequest(r *http.Request, value any) error {
	if err := DecodeJSON(r.Body, value); err != nil {
		return fmt.Errorf("decode page request: %w", errcode.InvalidArgument.New(err.Error()))
	}
	return nil
}
