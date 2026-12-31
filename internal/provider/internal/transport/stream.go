package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// SSE 帧中承载事件名称与正文的字段。
const (
	sseFieldEvent = "event"
	sseFieldData  = "data"
)

// ReadSSE 逐事件读取 SSE 名称与正文，在不完整事件处返回读取错误。
func ReadSSE(r io.Reader, handle func(event, data string) error) error {
	reader := bufio.NewReader(r)
	event := ""
	var data strings.Builder
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch {
		case line == "" && readErr == nil:
			// 空行结束一个事件。
			if data.Len() > 0 {
				if err := handle(event, strings.TrimSuffix(data.String(), "\n")); err != nil {
					return err
				}
			}
			event = ""
			data.Reset()
		case field == sseFieldEvent:
			event = value
		case field == sseFieldData:
			data.WriteString(value)
			data.WriteByte('\n')
		}
		// 以 ":" 开头的注释行与未知字段按 SSE 规范忽略。
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return fmt.Errorf("read provider stream: %w", readErr)
			}
			if data.Len() > 0 {
				return errors.New("provider stream ended in the middle of an event")
			}
			return nil
		}
	}
}

// SDKFieldsValid 同时核对 SDK 解码有效性与原始标量类型。
func SDKFieldsValid[T any](fields ...interface {
	Valid() bool
	Raw() string
}) bool {
	for _, field := range fields {
		raw := field.Raw()
		if raw == "" || raw == jsonNull {
			continue
		}
		var value T
		if !field.Valid() || json.Unmarshal([]byte(raw), &value) != nil {
			return false
		}
	}
	return true
}

// IsJSONObject 判断输入是否包含一个完整 JSON 对象。
func IsJSONObject(raw []byte) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}

// CancelableEmit 停止交付 SDK 缓冲事件，保留调用方回调的原始错误。
func CancelableEmit[T any](ctx context.Context, emit func(T) error) func(T) error {
	return func(event T) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(event); err != nil {
			return err
		}

		return ctx.Err()
	}
}

// TokenCount 区分 SDK 未收到的字段与明确报告的零值。
func TokenCount(field interface{ Valid() bool }, value int64) *int {
	if !field.Valid() {
		return nil
	}
	return new(int(value))
}

// TokenTotal 将已报告的附加计数计入基础值。缺少基础计数时总量仍未知。
func TokenTotal(base *int, extras ...*int) *int {
	if base == nil {
		return nil
	}
	total := *base
	for _, count := range extras {
		if count != nil {
			total += *count
		}
	}
	return &total
}
