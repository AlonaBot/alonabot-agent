package httpapi

import (
	_ "embed"
	"encoding/json"
	"log/slog"
	"net/http"
)

// DecodeModelRequest 解码模型管理请求，失败时返回带完整解码原因的 HTTP 400。
func DecodeModelRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := DecodeJSON(r.Body, value); err != nil {
		WriteModelError(w, http.StatusBadRequest, "Invalid model request JSON: "+err.Error())
		return false
	}
	return true
}

// WriteModelError 写入包含 description 的 JSON 错误响应。
func WriteModelError(w http.ResponseWriter, status int, description string) {
	WriteModelJSON(w, status, struct {
		Description string `json:"description"`
	}{Description: description})
}

// WriteModelJSON 设置 JSON 响应头和状态码，再编码完整结果。
func WriteModelJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Debug("write model response failed", "error", err)
	}
}
